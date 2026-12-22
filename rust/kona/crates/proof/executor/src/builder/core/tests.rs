use crate::{
    BlockBuildingOutcome, ExecutorError, MAX_RLP_BLOCK_SIZE, StatelessL2Builder,
    test_utils::{
        ExecutorTestFixture, LoadedExecutorTestFixture, execute_loaded_fixture, load_test_fixture,
        run_test_fixture,
    },
};
use alloy_consensus::{Block, BlockBody, Header, Sealed, Transaction};
use alloy_eips::{Decodable2718, Encodable2718};
use alloy_primitives::{Address, Bytes, Sealable, U256};
use alloy_rlp::Encodable;
use kona_mpt::NoopTrieHinter;
use op_alloy_consensus::{OpReceipt, OpTxEnvelope, SDMGasEntry, build_post_exec_tx};
use op_evm2::constants::{BASE_FEE_RECIPIENT, OPERATOR_FEE_RECIPIENT};
use rstest::rstest;
use std::{
    collections::{BTreeMap, BTreeSet},
    path::PathBuf,
};

/// Path to the fixture used by all post-exec tests.
///
/// The chosen fixture must contain a regular (non-deposit, non-post-exec) tx at index 1, since
/// several tests target that index when constructing payload entries.
fn post_exec_fixture_path() -> PathBuf {
    // [MANTLE] A Mantle fixture: OP Sepolia fixtures cannot be decoded here at all, because their
    // deposits carry the 8-field OP wire format while Mantle's `TxDeposit` requires the BVM_ETH
    // `eth_value` field, so RLP decoding overflows into `input`.
    //
    // Mantle Sepolia (sepolia-testnet-qa1, chain 5003) block 26157064, regenerated in the kona
    // v1.8.0 sync. It replaces sepolia-qa3 block 2510026, which upstream's v1.8.0 PostExec tests
    // outgrew: they need the block to be pre-Isthmus (qa3 activates every fork at genesis; on
    // Mantle, Isthmus == Arsia) and to hold at least 10 transactions (the sparse-entry test
    // references tx index 9; 2510026 has 2). 26157064 is a deposit at index 0 followed by ten
    // regular transactions, at timestamp 1753858801 — inside `[Skadi, Limb)`, which also keeps it
    // clear of the EIP-7825 gas-cap question open from Limb onward.
    //
    // [MANTLE] On op-evm2 it is the last pre-Arsia fixture, kept only for these tests: op-evm2
    // executes from Arsia only and refuses an earlier block before its first transaction
    // (`op_evm2::MantlePreArsiaBlock`), so the tests that execute a transaction are ignored, while
    // the ones that fail in the payload check before it still run. Replace it with a post-Arsia
    // block of at least ten transactions (none of the current post-Arsia fixtures has more than
    // eight), then delete it (MANTLE_CHANGES.md §3.16).
    PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("testdata/block-26157064.tar.gz")
}

fn fixture_block_number(parent_header: &Header) -> u64 {
    parent_header.number + 1
}

fn append_post_exec_tx(
    transactions: &mut Vec<alloy_primitives::Bytes>,
    block_number: u64,
    gas_refund_entries: Vec<SDMGasEntry>,
) {
    let tx = build_post_exec_tx(block_number, gas_refund_entries);
    let mut encoded = Vec::with_capacity(tx.eip2718_encoded_length());
    tx.encode_2718(&mut encoded);
    transactions.push(encoded.into());
}

/// Asserts that `err` is a post-exec validation failure containing `expected`.
///
/// Matches both the parser-level [`ExecutorError::InvalidPostExecPayload`] and the
/// execution-level `OpBlockExecutionError::InvalidPostExecPayload` wrapped in
/// [`ExecutorError::ExecutionError`], since both render with the substring
/// `"invalid post-exec payload"`.
fn assert_post_exec_validation_failure(err: ExecutorError, expected: &str) {
    let err = err.to_string();
    assert!(err.to_lowercase().contains("invalid post-exec payload"), "unexpected error: {err}");
    assert!(err.contains(expected), "expected {err:?} to contain {expected:?}");
}

/// Executes a fixture and reads selected balances from its resulting state trie.
fn execute_loaded_fixture_with_balances(
    loaded: LoadedExecutorTestFixture,
    sdm_active_override: Option<bool>,
    addresses: &BTreeSet<Address>,
) -> (BlockBuildingOutcome<OpReceipt>, BTreeMap<Address, U256>) {
    let LoadedExecutorTestFixture { fixture_dir: _fixture_dir, fixture, provider } = loaded;
    let ExecutorTestFixture { rollup_config, parent_header, executing_payload, .. } = fixture;

    let mut executor = StatelessL2Builder::new(
        &rollup_config,
        provider,
        NoopTrieHinter,
        parent_header.seal_slow(),
    );
    executor.set_sdm_active_override(sdm_active_override);
    let outcome = executor.build_block(executing_payload).expect("fixture executes");
    let balances = addresses
        .iter()
        .map(|address| {
            let balance = executor
                .trie_db
                .get_trie_account(address)
                .expect("account proof is available")
                .unwrap_or_else(|| panic!("account {address} exists"))
                .balance;
            (*address, balance)
        })
        .collect();

    (outcome, balances)
}

// [MANTLE] Every fixture but the post-exec one, `block-26157064`: it is pre-Arsia, which op-evm2
// does not execute (see `post_exec_fixture_path`). Mantle's other pre-Arsia fixtures were removed
// for the same reason (MANTLE_CHANGES.md §3.16); add only post-Arsia fixtures here.
#[rstest]
#[tokio::test]
async fn test_statelessly_execute_block(
    #[base_dir = "./testdata"]
    #[files("*.tar.gz")]
    #[exclude(r"block-26157064\.tar\.gz$")]
    path: PathBuf,
) {
    run_test_fixture(path).await;
}

/// Verifies the default fallthrough: with no override, [`StatelessL2Builder`] consults the
/// rollup config, where SDM is currently unscheduled and reports inactive.
#[tokio::test]
async fn post_exec_sdm_inherit_rejects_post_exec_tx() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        Vec::new(),
    );

    let err = execute_loaded_fixture(loaded, None).unwrap_err();
    assert_post_exec_validation_failure(err, "SDM not active");
}

/// Verifies the explicit-override deactivation path. Pairs with
/// [`post_exec_sdm_inherit_rejects_post_exec_tx`] above, which exercises the inherit branch.
#[tokio::test]
async fn post_exec_sdm_forced_inactive_rejects_appended_post_exec_tx() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        Vec::new(),
    );

    let err = execute_loaded_fixture(loaded, Some(false)).unwrap_err();
    assert_post_exec_validation_failure(err, "SDM not active");
}

#[tokio::test]
async fn post_exec_sdm_enabled_rejects_wrong_block_number() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number + 1,
        Vec::new(),
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "does not match block number");
}

#[tokio::test]
async fn post_exec_sdm_enabled_rejects_duplicate_post_exec_txs() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    let transactions = loaded.fixture.executing_payload.transactions.as_mut().unwrap();
    append_post_exec_tx(transactions, block_number, Vec::new());
    append_post_exec_tx(transactions, block_number, Vec::new());

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "multiple post-exec transactions");
}

#[tokio::test]
async fn post_exec_rejects_empty_payload_entries() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        Vec::new(),
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "empty post-exec payload gas refund entries");
}

#[tokio::test]
async fn post_exec_rejects_entries_exceeding_block_transaction_count() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    let transactions = loaded.fixture.executing_payload.transactions.as_mut().unwrap();
    let entries =
        (0..=transactions.len() as u64).map(|index| SDMGasEntry { index, gas_refund: 1 }).collect();
    append_post_exec_tx(transactions, block_number, entries);

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "gas refund entries but only");
}

#[tokio::test]
async fn post_exec_rejects_zero_refund() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        vec![SDMGasEntry { index: 1, gas_refund: 0 }],
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "zero post-exec payload refund for tx index 1");
}

#[tokio::test]
async fn post_exec_rejects_decreasing_entries() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        vec![SDMGasEntry { index: 2, gas_refund: 1 }, SDMGasEntry { index: 1, gas_refund: 1 }],
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "tx index 1 follows 2");
}

#[tokio::test]
#[ignore = "[MANTLE] the post-exec fixture is pre-Arsia, which op-evm2 does not execute"]
async fn post_exec_accepts_sparse_ordered_entries() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        vec![SDMGasEntry { index: 1, gas_refund: 1 }, SDMGasEntry { index: 9, gas_refund: 1 }],
    );

    execute_loaded_fixture(loaded, Some(true)).expect("sparse ordered entries must execute");
}

#[tokio::test]
#[ignore = "[MANTLE] the post-exec fixture is pre-Arsia, which op-evm2 does not execute"]
async fn post_exec_nonzero_payload_applies_refunds() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    let timestamp = loaded.fixture.executing_payload.payload_attributes.timestamp;
    assert!(
        !loaded.fixture.rollup_config.is_isthmus_active(timestamp),
        "fixture must remain pre-Isthmus so operator-fee settlement is zero"
    );

    let recovered = loaded
        .fixture
        .executing_payload
        .recovered_transactions()
        .collect::<Result<Vec<_>, _>>()
        .expect("fixture transactions recover");
    // [MANTLE] Upstream pins the fixture at exactly ten transactions and asserts eight refunds
    // below. Mantle's fixture (see `post_exec_fixture_path`) has eleven, and a Mantle Sepolia block
    // in the usable window with exactly ten is impractical to find, so both counts are derived
    // from the fixture instead. Every balance and gas assertion below already works from
    // `refunded` / `refund_total`, so the check is unchanged; only the two literals moved.
    assert!(recovered.len() >= 10, "fixture must contain at least ten pre-PostExec transactions");

    // Leave the deposit at index 0 and the first regular transaction unrefunded, then refund one
    // gas from each of the remaining transactions.
    let refunded = &recovered[2..];
    let refund_senders = refunded.iter().map(|tx| tx.signer()).collect::<BTreeSet<_>>();
    let beneficiary = loaded.fixture.executing_payload.payload_attributes.suggested_fee_recipient;
    assert_ne!(beneficiary, BASE_FEE_RECIPIENT);
    assert_ne!(beneficiary, OPERATOR_FEE_RECIPIENT);
    assert_ne!(BASE_FEE_RECIPIENT, OPERATOR_FEE_RECIPIENT);
    assert!(
        refund_senders.iter().all(|sender| ![
            beneficiary,
            BASE_FEE_RECIPIENT,
            OPERATOR_FEE_RECIPIENT
        ]
        .contains(sender)),
        "refund senders must not alias fee recipients"
    );

    let mut affected_accounts = refund_senders.clone();
    // [MANTLE] Upstream also reads `OPERATOR_FEE_RECIPIENT`. On Mantle the operator fee starts at
    // Arsia, so a pre-Arsia block never touches that vault and the witness generated from the real
    // chain has no proof for it (`Preimage not found`). See the matching note at the end of the
    // test.
    affected_accounts.extend([beneficiary, BASE_FEE_RECIPIENT]);
    let (baseline, baseline_balances) = execute_loaded_fixture_with_balances(
        load_test_fixture(post_exec_fixture_path()).await,
        None,
        &affected_accounts,
    );

    let transactions = loaded.fixture.executing_payload.transactions.as_mut().unwrap();
    let gas_refund_entries = (2..transactions.len())
        .map(|index| SDMGasEntry { index: index as u64, gas_refund: 1 })
        .collect::<Vec<_>>();
    let refund_total = gas_refund_entries.len() as u64;
    assert_eq!(refund_total, recovered.len() as u64 - 2);
    append_post_exec_tx(transactions, block_number, gas_refund_entries);

    let (outcome, refunded_balances) =
        execute_loaded_fixture_with_balances(loaded, Some(true), &affected_accounts);
    assert_eq!(
        outcome.execution_result.receipts.len(),
        baseline.execution_result.receipts.len() + 1
    );
    assert!(matches!(outcome.execution_result.receipts.last(), Some(OpReceipt::PostExec(_))));
    assert_eq!(
        outcome.execution_result.gas_used,
        baseline.execution_result.gas_used - refund_total
    );
    assert_eq!(outcome.header.gas_used, baseline.header.gas_used - refund_total);

    let base_fee = baseline.header.base_fee_per_gas.expect("fixture has a base fee");
    let mut expected_sender_credits = BTreeMap::<Address, U256>::new();
    let mut expected_beneficiary_debit = U256::ZERO;
    for tx in refunded {
        let effective_gas_price = tx.inner().effective_gas_price(Some(base_fee));
        *expected_sender_credits.entry(tx.signer()).or_default() += U256::from(effective_gas_price);
        expected_beneficiary_debit +=
            U256::from(effective_gas_price.saturating_sub(u128::from(base_fee)));
    }
    let expected_base_fee_debit = U256::from(base_fee) * U256::from(refund_total);

    for (sender, expected_credit) in expected_sender_credits {
        assert_eq!(
            refunded_balances[&sender],
            baseline_balances[&sender] + expected_credit,
            "refunded sender {sender} must receive its exact effective-gas-price credit"
        );
    }
    assert_eq!(
        refunded_balances[&beneficiary],
        baseline_balances[&beneficiary]
            .checked_sub(expected_beneficiary_debit)
            .expect("beneficiary funds the priority-fee refund"),
        "beneficiary must fund the exact priority-fee share"
    );
    assert_eq!(
        refunded_balances[&BASE_FEE_RECIPIENT],
        baseline_balances[&BASE_FEE_RECIPIENT]
            .checked_sub(expected_base_fee_debit)
            .expect("base-fee recipient funds the base-fee refund"),
        "base-fee recipient must fund the exact base-fee share"
    );
    // [MANTLE] Upstream asserts here that the operator-fee recipient's balance is unchanged. With
    // Mantle's fixture that holds in a stronger form: the witness carries no proof for the vault,
    // so any read of it during the refunded execution above would have failed with
    // `Preimage not found` and `execute_loaded_fixture_with_balances` would have panicked. The
    // execution succeeding therefore shows the settlement never touched the vault at all.

    let total = |balances: &BTreeMap<Address, U256>| {
        balances.values().copied().fold(U256::ZERO, |total, balance| total + balance)
    };
    assert_eq!(
        total(&refunded_balances),
        total(&baseline_balances),
        "settlement must only transfer value among affected accounts"
    );
    assert_ne!(outcome.header.state_root, baseline.header.state_root);
    assert_ne!(outcome.header.transactions_root, baseline.header.transactions_root);
    assert_ne!(outcome.header.receipts_root, baseline.header.receipts_root);
}

#[tokio::test]
// [MANTLE] Its entry is checked as the deposit at index 0 executes, which op-evm2 now refuses on
// this pre-Arsia fixture before any transaction (`op_evm2::MantlePreArsiaBlock`).
#[ignore = "[MANTLE] the post-exec fixture is pre-Arsia, which op-evm2 does not execute"]
async fn post_exec_payload_rejects_deposit_target() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        vec![SDMGasEntry { index: 0, gas_refund: 1 }],
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "payload entry targets deposit tx index 0");
}

#[tokio::test]
#[ignore = "[MANTLE] the post-exec fixture is pre-Arsia, which op-evm2 does not execute"]
async fn post_exec_payload_rejects_post_exec_target() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    let post_exec_index =
        loaded.fixture.executing_payload.transactions.as_ref().unwrap().len() as u64;
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        vec![SDMGasEntry { index: post_exec_index, gas_refund: 1 }],
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(
        err,
        &format!("payload entry targets post-exec tx index {post_exec_index}"),
    );
}

#[tokio::test]
async fn post_exec_payload_rejects_duplicate_entries() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        vec![SDMGasEntry { index: 1, gas_refund: 1 }, SDMGasEntry { index: 1, gas_refund: 2 }],
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "duplicate post-exec payload entry for tx index 1");
}

#[tokio::test]
#[ignore = "[MANTLE] the post-exec fixture is pre-Arsia, which op-evm2 does not execute"]
async fn post_exec_payload_rejects_unconsumed_entry() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    let out_of_range_index =
        loaded.fixture.executing_payload.transactions.as_ref().unwrap().len() as u64 + 1;
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        vec![SDMGasEntry { index: out_of_range_index, gas_refund: 1 }],
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "unconsumed post-exec payload entries");
}

#[tokio::test]
#[ignore = "[MANTLE] the post-exec fixture is pre-Arsia, which op-evm2 does not execute"]
async fn post_exec_payload_rejects_refund_exceeding_gas_used() {
    let mut loaded = load_test_fixture(post_exec_fixture_path()).await;
    let block_number = fixture_block_number(&loaded.fixture.parent_header);
    append_post_exec_tx(
        loaded.fixture.executing_payload.transactions.as_mut().unwrap(),
        block_number,
        vec![SDMGasEntry { index: 1, gas_refund: u64::MAX }],
    );

    let err = execute_loaded_fixture(loaded, Some(true)).unwrap_err();
    assert_post_exec_validation_failure(err, "exceeds evm_gas_used");
}

/// `[MANTLE]` op-evm2 implements Mantle from Arsia only and refuses a pre-Arsia block rather than
/// execute it under OP's rules (`op_evm2::MantlePreArsiaBlock`). The refusal reaches kona as a
/// node-local error: the driver must not replace the block with its deposits. `block-26157064` is
/// pre-Arsia Mantle Sepolia.
#[tokio::test]
async fn pre_arsia_mantle_block_is_refused() {
    let loaded = load_test_fixture(post_exec_fixture_path()).await;
    assert!(
        !loaded
            .fixture
            .rollup_config
            .is_mantle_arsia_active(loaded.fixture.executing_payload.payload_attributes.timestamp),
        "the fixture must be pre-Arsia"
    );

    let err = execute_loaded_fixture(loaded, None).unwrap_err();

    assert!(!err.is_invalid_payload(), "{err}");
    assert!(err.to_string().contains("before Arsia"), "{err}");
}

fn fixture_path(name: &str) -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("testdata").join(name)
}

/// `[MANTLE]` From Jovian (Arsia on Mantle), a fork activation block holds only deposits; a user
/// transaction in it makes the block invalid, so the driver replaces it with its deposits.
/// `block-36438664` is Mantle Sepolia's Arsia activation block, with deposits only.
#[tokio::test]
async fn fork_activation_block_rejects_user_tx() {
    use alloy_op_hardforks::OpHardforks;

    let user_tx = load_test_fixture(fixture_path("block-2300046.tar.gz"))
        .await
        .fixture
        .executing_payload
        .transactions
        .unwrap()[1]
        .clone();
    let mut loaded = load_test_fixture(fixture_path("block-36438664.tar.gz")).await;
    let config = &loaded.fixture.rollup_config;
    assert!(
        config.is_no_user_tx_activation_block(
            loaded.fixture.parent_header.timestamp,
            loaded.fixture.executing_payload.payload_attributes.timestamp,
        ),
        "the fixture must be a fork activation block"
    );
    // The transaction is from another chain: without the rule it still fails, as an invalid
    // transaction, so the message pins the rule that rejected it.
    loaded.fixture.executing_payload.transactions.as_mut().unwrap().push(user_tx);

    let err = execute_loaded_fixture(loaded, None).unwrap_err();

    assert!(err.is_invalid_payload(), "{err}");
    assert!(err.to_string().contains("non-deposit transactions in fork activation block"), "{err}");
}

/// From Jovian, the next base fee is computed from the larger of the parent's gas used and its
/// DA footprint (`blob_gas_used`): a block filled by either one alone raises the base fee.
#[rstest]
#[case::filled_by_da(false, true)]
#[case::filled_by_gas(true, false)]
#[tokio::test]
async fn jovian_base_fee_uses_the_larger_of_gas_and_da_footprint(
    #[case] gas_full: bool,
    #[case] da_full: bool,
) {
    let LoadedExecutorTestFixture { fixture_dir: _fixture_dir, fixture, provider } =
        load_test_fixture(fixture_path("block-2300046.tar.gz")).await;
    let config = &fixture.rollup_config;
    let mut parent = fixture.parent_header.clone();
    assert!(config.is_jovian_active(parent.timestamp), "the parent must be post-Jovian");
    parent.gas_used = if gas_full { parent.gas_limit } else { 0 };
    parent.blob_gas_used = Some(if da_full { parent.gas_limit } else { 0 });
    let parent_base_fee = parent.base_fee_per_gas.unwrap();

    let builder =
        StatelessL2Builder::new(config, provider, NoopTrieHinter, parent.clone().seal_slow());
    let attrs = &fixture.executing_payload;
    let (params, min_base_fee) =
        StatelessL2Builder::<crate::NoopTrieDBProvider, NoopTrieHinter>::active_base_fee_params(
            config,
            &parent,
            attrs.payload_attributes.timestamp,
        )
        .unwrap();
    let env = builder.evm_env(&parent, attrs, &params, min_base_fee).unwrap();

    let full = alloy_eips::calc_next_block_base_fee(
        parent.gas_limit,
        parent.gas_limit,
        parent_base_fee,
        params,
    )
    .max(min_base_fee);
    let empty = alloy_eips::calc_next_block_base_fee(0, parent.gas_limit, parent_base_fee, params)
        .max(min_base_fee);
    assert!(full > empty, "the case must tell the two inputs apart");
    assert_eq!(env.block.basefee, U256::from(full));
}

/// The precompiles a [`StatelessL2Builder`] executes with are the injected factory's (a zkVM
/// program injects accelerated ones), called with the block's spec.
#[tokio::test]
async fn with_precompiles_uses_injected_factory() {
    use op_evm2::OpSpecId;
    use std::{cell::RefCell, rc::Rc};

    let LoadedExecutorTestFixture { fixture_dir: _fixture_dir, fixture, provider } =
        load_test_fixture(fixture_path("block-2300046.tar.gz")).await;
    let seen = Rc::new(RefCell::new(Vec::new()));
    let recorded = Rc::clone(&seen);
    let factory = move |spec: OpSpecId| {
        recorded.borrow_mut().push(spec);
        op_evm2::op_precompiles(spec)
    };

    let mut builder = StatelessL2Builder::with_precompiles(
        &fixture.rollup_config,
        factory,
        provider,
        NoopTrieHinter,
        fixture.parent_header.seal_slow(),
    );
    let outcome = builder.build_block(fixture.executing_payload).unwrap();

    assert_eq!(outcome.header.hash(), fixture.expected_block_hash);
    assert!(seen.borrow().contains(&OpSpecId::ARSIA), "factory calls: {:?}", seen.borrow());
}

/// `[MANTLE]` op-evm2 resolves the spec through `OpHardforks`, which reaches Mantle's forks only
/// through `RollupConfig`'s overrides of the trait's `false` defaults: without them, a post-Arsia
/// block resolves to `JOVIAN`.
#[tokio::test]
async fn mantle_spec_resolves_arsia_from_the_rollup_config() {
    use op_evm2::{OpSpecId, env::spec_by_timestamp_after_bedrock};

    let loaded = load_test_fixture(fixture_path("block-36438664.tar.gz")).await;
    let config = &loaded.fixture.rollup_config;
    let arsia = config.mantle_hardforks.mantle_arsia_time.expect("Arsia is scheduled");
    // The fixture is the activation block, so the config is one with Arsia after genesis.
    assert!(loaded.fixture.parent_header.timestamp < arsia);
    assert!(loaded.fixture.executing_payload.payload_attributes.timestamp >= arsia);

    assert_eq!(spec_by_timestamp_after_bedrock(config, arsia), OpSpecId::ARSIA);
    assert_ne!(spec_by_timestamp_after_bedrock(config, arsia - 1), OpSpecId::ARSIA);
}

/// `block-2300046` with a deposit appended whose input is `input_len` bytes. The deposit's gas
/// limit is below its intrinsic gas, so it fails, but the block still includes it: a block of any
/// size, within the gas limit, that needs no state beyond the fixture's.
async fn fixture_with_deposit_input(input_len: usize) -> LoadedExecutorTestFixture {
    let mut loaded = load_test_fixture(fixture_path("block-2300046.tar.gz")).await;
    let txs = loaded.fixture.executing_payload.transactions.as_mut().unwrap();
    let OpTxEnvelope::Deposit(l1_info) = OpTxEnvelope::decode_2718_exact(&txs[0]).unwrap() else {
        panic!("the first transaction is the L1 info deposit")
    };
    let mut deposit = l1_info.into_inner();
    deposit.input = vec![0u8; input_len].into();
    deposit.gas_limit = 21_000;
    txs.push(OpTxEnvelope::Deposit(Sealed::new(deposit)).encoded_2718().into());
    loaded
}

/// The block's RLP length as alloy encodes the whole block, for `txs` under `header`.
fn block_rlp_length(header: &Header, txs: &[Bytes]) -> usize {
    let transactions =
        txs.iter().map(|tx| OpTxEnvelope::decode_2718_exact(tx).unwrap()).collect::<Vec<_>>();
    // Shanghai is active, so the body carries an empty withdrawals list.
    let body = BlockBody { transactions, ommers: vec![], withdrawals: Some(Default::default()) };
    Block::<OpTxEnvelope>::new(header.clone(), body).length()
}

/// `[MANTLE]` From Limb, a block larger than EIP-7934's limit is an invalid payload, as Mantle's
/// op-geth has it (`BlockValidator.ValidateBody`), so the driver replaces it with its deposits.
/// A block of exactly the limit is valid.
#[tokio::test]
async fn block_above_the_eip7934_limit_is_invalid() {
    // A probe a few kilobytes below the limit, to find the input length that hits it exactly.
    let probe_len = MAX_RLP_BLOCK_SIZE - 4_096;
    let loaded = fixture_with_deposit_input(probe_len).await;
    let txs = loaded.fixture.executing_payload.transactions.clone().unwrap();
    let probe = execute_loaded_fixture(loaded, None).unwrap();
    let probe_size = block_rlp_length(&probe.header, &txs);
    assert!(probe_size < MAX_RLP_BLOCK_SIZE);
    let exact_len = probe_len + (MAX_RLP_BLOCK_SIZE - probe_size);

    let loaded = fixture_with_deposit_input(exact_len).await;
    let txs = loaded.fixture.executing_payload.transactions.clone().unwrap();
    let outcome = execute_loaded_fixture(loaded, None).expect("a block of the limit is valid");
    assert_eq!(block_rlp_length(&outcome.header, &txs), MAX_RLP_BLOCK_SIZE);

    let err =
        execute_loaded_fixture(fixture_with_deposit_input(exact_len + 1).await, None).unwrap_err();
    assert!(
        matches!(err, ExecutorError::BlockTooLarge { size, max }
            if size == MAX_RLP_BLOCK_SIZE + 1 && max == MAX_RLP_BLOCK_SIZE),
        "{err}"
    );
    assert!(err.is_invalid_payload(), "{err}");
}
