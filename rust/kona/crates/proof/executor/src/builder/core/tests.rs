use crate::{
    BlockBuildingOutcome, ExecutorError, MAX_RLP_BLOCK_SIZE, StatelessL2Builder, TrieDB,
    TrieDBProvider,
    db::tests::record_preimages,
    test_utils::{
        ExecutorTestFixture, LoadedExecutorTestFixture, execute_loaded_fixture, load_test_fixture,
        run_test_fixture,
    },
};
use alloy_consensus::{
    Block, BlockBody, Header, Sealed, SignableTransaction, Transaction, TxEip1559, TxReceipt,
};
use alloy_eips::{Decodable2718, Encodable2718};
use alloy_primitives::{Address, B256, Bytes, Sealable, Signature, U256, keccak256, map::HashMap};
use alloy_rlp::{Decodable, Encodable};
use evm2::{
    block::bundle_state::{AccountStatus, BundleAccount, BundleState, StorageSlot},
    evm::{AccountInfo, Database},
};
use kona_mpt::{NoopTrieHinter, TrieNode, TrieProvider};
use kona_protocol::Predeploys;
use op_alloy_consensus::{OpReceipt, OpTxEnvelope, SDMGasEntry, build_post_exec_tx};
use op_evm2::constants::{
    BASE_FEE_RECIPIENT, BASE_FEE_SCALAR_OFFSET, ECOTONE_L1_FEE_SCALARS_SLOT, GAS_ORACLE_CONTRACT,
    L1_BASE_FEE_SLOT, L1_BLOCK_CONTRACT, OPERATOR_FEE_RECIPIENT, TOKEN_RATIO_SLOT,
};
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

/// The address, balance, code and storage of an account of an [`InMemoryState`].
type StateAccount = (Address, U256, Bytes, Vec<(U256, U256)>);

/// A state held in memory: every node of its tries, and its code.
#[derive(Debug, Default)]
struct InMemoryState {
    nodes: HashMap<B256, Bytes>,
    codes: HashMap<B256, Bytes>,
}

impl TrieProvider for InMemoryState {
    type Error = String;

    fn trie_node_by_hash(&self, key: B256) -> Result<TrieNode, Self::Error> {
        let node = self.nodes.get(&key).ok_or_else(|| format!("no trie node {key}"))?;
        TrieNode::decode(&mut node.as_ref()).map_err(|err| err.to_string())
    }
}

impl TrieDBProvider for InMemoryState {
    fn bytecode_by_hash(&self, hash: B256) -> Result<Bytes, Self::Error> {
        self.codes.get(&hash).cloned().ok_or_else(|| format!("no code {hash}"))
    }

    fn header_by_hash(&self, hash: B256) -> Result<Header, Self::Error> {
        Err(format!("no header {hash}"))
    }
}

impl InMemoryState {
    /// The state of `accounts` and its root.
    fn new(accounts: Vec<StateAccount>) -> (Self, B256) {
        let mut this = Self::default();
        let mut bundle = BundleState::default();
        for (address, balance, code, slots) in accounts {
            let mut info = AccountInfo { balance, nonce: 1, ..Default::default() };
            if !code.is_empty() {
                info.code_hash = keccak256(&code);
                this.codes.insert(info.code_hash, code);
            }
            let storage = slots
                .into_iter()
                .map(|(slot, value)| (slot, StorageSlot::new_changed(U256::ZERO, value)))
                .collect();
            let account =
                BundleAccount::new(None, Some(info), storage, AccountStatus::InMemoryChange);
            bundle.state.insert(address, account);
        }
        let mut db =
            TrieDB::new(Header::default().seal_slow(), crate::NoopTrieDBProvider, NoopTrieHinter);
        let root = db.state_root(&bundle).unwrap();
        record_preimages(db.root(), &mut this.nodes);
        for storage_root in db.storage_roots().values() {
            record_preimages(storage_root, &mut this.nodes);
        }
        (this, root)
    }
}

/// `[MANTLE]` A token ratio set in a block scales the L1 data fee of the next transaction, whether
/// a transaction calls `GasOracle` directly or through a contract, as a multisig does: op-geth
/// reads the ratio for every transaction. No fixture that op-evm2 executes has more than one
/// transaction of a user, so none has one after a change of the ratio.
#[rstest]
#[case::directly(GAS_ORACLE_CONTRACT)]
#[case::through_a_contract(Address::repeat_byte(0xc2))]
#[tokio::test]
async fn token_ratio_set_in_a_block_applies_from_the_next_transaction(#[case] callee: Address) {
    const RATIO: u64 = 5;
    let fixture = load_test_fixture(fixture_path("block-2300046.tar.gz")).await.fixture;
    let config = &fixture.rollup_config;

    // The senders are whoever the signature recovers to, so the state funds them.
    let tx = |to: Address, input: Bytes| {
        let tx = TxEip1559 {
            chain_id: config.l2_chain_id.id(),
            nonce: 1,
            gas_limit: 200_000,
            max_fee_per_gas: 1_000_000_000_000,
            to: to.into(),
            input,
            ..Default::default()
        };
        let signed = tx.into_signed(Signature::test_signature());
        (signed.recover_signer().unwrap(), Bytes::from(OpTxEnvelope::from(signed).encoded_2718()))
    };
    let ratio = Bytes::from(U256::from(RATIO).to_be_bytes::<32>());
    // The first and last transactions differ only in one byte of the recipient, so they pay the
    // same L1 data fee but for the ratio.
    let (first, first_tx) = tx(Address::repeat_byte(0xa1), Bytes::new());
    let (setter, set_ratio) = tx(callee, ratio);
    let (last, last_tx) = tx(Address::repeat_byte(0xa2), Bytes::new());
    assert_eq!(BTreeSet::from([first, setter, last]).len(), 3, "three senders of one nonce each");

    // `GasOracle` stores the first word of its calldata in slot 0, the token ratio. The contract
    // passes its own calldata on to it.
    let store_word = Bytes::from_static(&[0x60, 0x00, 0x35, 0x60, 0x00, 0x55, 0x00]);
    let call_gas_oracle = [
        &[0x60, 0x20, 0x60, 0x00, 0x60, 0x00, 0x37][..],
        &[0x60, 0x00, 0x60, 0x00, 0x60, 0x20, 0x60, 0x00, 0x60, 0x00, 0x73],
        GAS_ORACLE_CONTRACT.as_slice(),
        &[0x5a, 0xf1, 0x00],
    ]
    .concat();
    let funds = U256::from(10u64).pow(U256::from(24));
    // Base fee scalar 1_000_000 and blob base fee scalar 0, in the slot of the Ecotone scalars.
    let scalars = U256::from(1_000_000u64) << (256 - (BASE_FEE_SCALAR_OFFSET + 4) * 8);
    let (state, state_root) = InMemoryState::new(vec![
        (first, funds, Bytes::new(), vec![]),
        (setter, funds, Bytes::new(), vec![]),
        (last, funds, Bytes::new(), vec![]),
        (GAS_ORACLE_CONTRACT, U256::ZERO, store_word, vec![(TOKEN_RATIO_SLOT, U256::from(1))]),
        (Address::repeat_byte(0xc2), U256::ZERO, call_gas_oracle.into(), vec![]),
        (
            L1_BLOCK_CONTRACT,
            U256::ZERO,
            Bytes::new(),
            vec![
                (L1_BASE_FEE_SLOT, U256::from(1_000_000_000u64)),
                (ECOTONE_L1_FEE_SCALARS_SLOT, scalars),
            ],
        ),
        (Predeploys::L2_TO_L1_MESSAGE_PASSER, U256::ZERO, Bytes::new(), vec![]),
    ]);
    let parent = Header { state_root, ..fixture.parent_header.clone() }.seal_slow();
    let mut attributes = fixture.executing_payload.clone();
    attributes.transactions = Some(vec![first_tx, set_ratio, last_tx]);

    let mut builder = StatelessL2Builder::new(config, state, NoopTrieHinter, parent);
    let outcome = builder.build_block(attributes).unwrap();

    let receipts = &outcome.execution_result.receipts;
    assert!(receipts.iter().all(|receipt| receipt.status()), "{receipts:?}");
    let slot = builder.trie_db.get_storage(&GAS_ORACLE_CONTRACT, &TOKEN_RATIO_SLOT).unwrap();
    assert_eq!(slot, U256::from(RATIO), "the block sets the ratio");
    let base_fee = outcome.header.base_fee_per_gas.unwrap();
    let mut gas_before = 0;
    let l1_fees = [first, setter, last].into_iter().zip(receipts).map(|(sender, receipt)| {
        let gas_used = receipt.cumulative_gas_used() - gas_before;
        gas_before = receipt.cumulative_gas_used();
        let balance = builder.trie_db.get_trie_account(&sender).unwrap().unwrap().balance;
        funds - balance - U256::from(gas_used * base_fee)
    });
    let l1_fees = l1_fees.collect::<Vec<_>>();
    // Every transaction is below the size that Fjord charges at least, so all three pay the same
    // but for the ratio. The one that sets it still pays the old one.
    assert!(!l1_fees[0].is_zero());
    assert_eq!(l1_fees[1], l1_fees[0], "the transaction that sets the ratio");
    assert_eq!(l1_fees[2], l1_fees[0] * U256::from(RATIO), "the next transaction");
}
