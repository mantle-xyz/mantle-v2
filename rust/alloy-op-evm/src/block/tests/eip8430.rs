//! Native AA pre-block state roots for activation, replay and repeated empty blocks.
mod acceptance;
mod call_trace;

use super::*;
use alloy_consensus::{
    TrieAccount,
    proofs::{state_root_unhashed, storage_root_unhashed},
};
use alloy_hardforks::{EthereumHardfork, EthereumHardforks};
use op_revm::precompiles::eip8430::{NONCE_MANAGER, TX_CONTEXT};
use revm::state::{AccountInfo, Bytecode};

#[derive(Clone, Copy)]
struct ActivateAt(u64);
impl EthereumHardforks for ActivateAt {
    fn ethereum_fork_activation(&self, _: EthereumHardfork) -> ForkCondition {
        ForkCondition::Never
    }
}
impl OpHardforks for ActivateAt {
    fn op_fork_activation(&self, _: OpHardfork) -> ForkCondition {
        ForkCondition::Never
    }
    fn is_mantle_eip8430_upgrade_active_at_timestamp(&self, timestamp: u64) -> bool {
        timestamp >= self.0
    }
}
fn empty_block(db: &mut State<InMemoryDB>, fork: ActivateAt, time: u64) {
    let spec = if time >= fork.0 { OpSpecId::MANTLE_EIP8430_UPGRADE } else { OpSpecId::ARSIA };
    let ctx = Context::mainnet()
        .with_tx(crate::OpTx(OpTransaction::builder().build_fill()))
        .with_cfg(CfgEnv::new_with_spec(spec))
        .with_chain(L1BlockInfo::default())
        .with_db(db)
        .with_block(BlockEnv { timestamp: U256::from(time), ..Default::default() });
    let evm: OpEvm<_, NoOpInspector, op_revm::precompiles::OpPrecompiles, crate::OpTx> =
        OpEvm::new(ctx.build_op_with_inspector(NoOpInspector {}), false);
    let receipts = OpAlloyReceiptBuilder::default();
    OpBlockExecutor::new(evm, OpBlockExecutionCtx::default(), fork, &receipts)
        .apply_pre_execution_changes()
        .unwrap();
}

#[test]
fn nonce_manager_genesis_activation_transition_replay_and_existing_code() {
    let slot = U256::from(7);
    let entry = U256::from(13);
    let stub_hash = keccak256([0xef]);
    for existing in [Bytes::new(), Bytes::from_static(&[0x60, 0, 0x00])] {
        let info = AccountInfo { nonce: 3, balance: U256::from(41), ..Default::default() }
            .with_code(Bytecode::new_legacy(existing.clone()));
        let mut parent = InMemoryDB::default();
        parent.insert_account_info(NONCE_MANAGER, info.clone());
        parent.insert_account_storage(NONCE_MANAGER, slot, entry).unwrap();

        for (activation, times) in [(0, vec![1, 2]), (100, vec![99, 100, 102]), (100, vec![100])] {
            let mut db =
                State::builder().with_database(parent.clone()).with_bundle_update().build();
            for time in times {
                empty_block(&mut db, ActivateAt(activation), time);
                let account = db.basic(NONCE_MANAGER).unwrap().unwrap();
                let changed = time >= activation && existing.is_empty();
                assert_eq!(account.code_hash, if changed { stub_hash } else { info.code_hash });
                assert_eq!(account.nonce, info.nonce);
                assert_eq!(account.balance, info.balance);
                let state_value = db.storage(NONCE_MANAGER, slot).unwrap();
                assert_eq!(state_value, entry);
                assert!(db.basic(TX_CONTEXT).unwrap().is_none());
                if time >= activation {
                    let code = account
                        .code
                        .unwrap_or_else(|| db.code_by_hash(account.code_hash).unwrap())
                        .original_bytes();
                    db.merge_transitions(
                        revm::database::states::bundle_state::BundleRetention::Reverts,
                    );
                    if changed {
                        assert_eq!(
                            db.bundle_state.contracts[&stub_hash].original_bytes().as_ref(),
                            &[0xef]
                        );
                    }
                    assert_eq!(
                        code,
                        if changed { Bytes::from_static(&[0xef]) } else { existing.clone() }
                    );
                }
                let leaf = TrieAccount {
                    nonce: account.nonce,
                    balance: account.balance,
                    code_hash: account.code_hash,
                    storage_root: storage_root_unhashed([(slot.into(), state_value)]),
                };
                let expected = if !existing.is_empty() {
                    alloy_primitives::b256!(
                        "faf03a65af1ac4bfb095fd604b34a8b0de93b094ebc365bc22268038afdf014f"
                    )
                } else if changed {
                    alloy_primitives::b256!(
                        "330670e6881c51a86ece0ab542b91f00233429ad7a51b4110aa4a95f18dec75c"
                    )
                } else {
                    alloy_primitives::b256!(
                        "474ffa222fda2ae1529672ef0a57e8e33cb9bbe8b4ecc25e473e82c85e0a8f36"
                    )
                };
                assert_eq!(state_root_unhashed([(NONCE_MANAGER, leaf)]), expected);
            }
        }
    }
    let mut db = State::builder().with_database(InMemoryDB::default()).build();
    empty_block(&mut db, ActivateAt(0), 1);
    assert_eq!(db.basic(NONCE_MANAGER).unwrap().unwrap().code_hash, stub_hash);
}

use alloy_consensus::transaction::SignerRecoverable;
use alloy_eips::Decodable2718;
use op_alloy::consensus::EIP8430_TX_TYPE_ID;
use serde_json::Value;

fn fixture() -> Value {
    serde_json::from_str(crate::EIP8430_BLOCK_FIXTURE).unwrap()
}

fn fixture_db(f: &Value) -> State<InMemoryDB> {
    let mut db = State::builder().with_database(InMemoryDB::default()).with_bundle_update().build();
    for row in f["accounts"].as_array().unwrap() {
        let account = AccountInfo {
            balance: row["balance"].as_str().unwrap().parse().unwrap(),
            ..Default::default()
        }
        .with_code(Bytecode::new_legacy(row["code"].as_str().unwrap().parse().unwrap()));
        db.insert_account(row["address"].as_str().unwrap().parse().unwrap(), account);
    }
    db
}

fn fixture_tx(row: &Value) -> Recovered<OpTxEnvelope> {
    let raw: Bytes = row["raw"].as_str().unwrap().parse().unwrap();
    let tx = OpTxEnvelope::decode_2718_exact(&raw).unwrap();
    let sender = tx.recover_signer().unwrap();
    Recovered::new_unchecked(tx, sender)
}

type FixtureExecutor<'a> = OpBlockExecutor<
    OpEvm<&'a mut State<InMemoryDB>, NoOpInspector, alloy_evm::precompiles::PrecompilesMap>,
    OpAlloyReceiptBuilder,
    ActivateAt,
>;

fn fixture_executor<'a>(
    db: &'a mut State<InMemoryDB>,
    f: &Value,
    limit: u64,
    inspect: bool,
) -> FixtureExecutor<'a> {
    fixture_executor_at(db, f, limit, inspect, ActivateAt(0))
}

fn fixture_executor_at<'a>(
    db: &'a mut State<InMemoryDB>,
    f: &Value,
    limit: u64,
    inspect: bool,
    fork: ActivateAt,
) -> FixtureExecutor<'a> {
    let env = fixture_env(f, limit, fork);
    let mut evm = OpEvmFactory::<crate::OpTx>::default().create_evm(db, env);
    evm.set_inspector_enabled(inspect);
    OpBlockExecutor::new(
        evm,
        OpBlockExecutionCtx::default(),
        fork,
        OpAlloyReceiptBuilder::default(),
    )
}

#[test]
fn block_admission_reserves_effective_limit_and_charges_only_actual_gas() {
    let f = fixture();
    let tx = fixture_tx(&f["transactions"][1]);
    let limit = tx.inner().as_eip8430().unwrap().body().effective_gas_limit().unwrap();
    assert_eq!(limit, tx.inner().gas_limit() + 5_100);
    for available in [limit - 1, limit] {
        let mut db = fixture_db(&f);
        let mut block = fixture_executor(&mut db, &f, available + 73, false);
        block.evm_gas_used = 73;
        block.apply_pre_execution_changes().unwrap();
        let result = block.execute_transaction(&tx);
        if available == limit {
            result.unwrap();
            assert_eq!(block.evm_gas_used, block.gas_used + 73);
            assert!(block.gas_used < limit);
        } else {
            assert!(matches!(
                result,
                Err(BlockExecutionError::Validation(
                    BlockValidationError::TransactionGasLimitMoreThanAvailableBlockGas { .. }
                ))
            ));
            assert!(block.receipts.is_empty());
            assert_eq!(block.evm_gas_used, 73);
        }
    }
}

#[test]
fn signed_native_block_build_import_and_declined_candidate() {
    let f = fixture();
    let rows = f["transactions"].as_array().unwrap();
    for (build, activation) in [
        (true, 0),
        (false, 0),
        (true, f["timestamp"].as_u64().unwrap()),
        (false, f["timestamp"].as_u64().unwrap()),
    ] {
        let mut db = fixture_db(&f);
        let mut block = fixture_executor_at(
            &mut db,
            &f,
            f["gasLimit"].as_u64().unwrap(),
            build,
            ActivateAt(activation),
        );
        block.apply_pre_execution_changes().unwrap();
        if build {
            let candidate = fixture_tx(&rows[1]);
            assert!(
                block
                    .execute_transaction_with_commit_condition(&candidate, |output| {
                        assert_eq!(output.eip8430.unwrap().committed_phases, 1);
                        CommitChanges::No
                    })
                    .unwrap()
                    .is_none()
            );
            assert!(block.receipts.is_empty());
            assert_eq!(block.gas_used, 0);
        }
        for row in rows {
            let tx = fixture_tx(row);
            if build {
                block
                    .execute_transaction_with_commit_condition(&tx, |_| CommitChanges::Yes)
                    .unwrap()
                    .unwrap();
            } else {
                block.execute_transaction(&tx).unwrap();
            }
            let receipt = block.receipts.last().unwrap();
            assert_eq!(receipt.ty(), EIP8430_TX_TYPE_ID);
            assert_eq!(receipt.status(), row["status"].as_bool().unwrap());
            let op_alloy::consensus::OpReceiptEnvelope::Eip8430(native) = receipt else {
                panic!("expected native receipt")
            };
            assert_eq!(native.receipt.committed_phases, row["committedPhases"].as_u64().unwrap());
            assert_eq!(receipt.logs().len() as u64, row["logs"].as_u64().unwrap());
            assert_eq!(
                Bytes::from(receipt.encoded_2718()),
                row["receipt"].as_str().unwrap().parse::<Bytes>().unwrap()
            );
        }
        let (_, output) = block.finish().unwrap();
        let receipts_root = alloy_consensus::proofs::calculate_receipt_root(&output.receipts);
        let state_root = fixture_state_root(&db);
        assert_eq!(receipts_root, f["receiptsRoot"].as_str().unwrap().parse::<B256>().unwrap());
        assert_eq!(state_root, f["stateRoot"].as_str().unwrap().parse::<B256>().unwrap());
    }
}

#[test]
fn native_post_exec_refund_follows_the_verified_payer() {
    let f = fixture();
    let tx = fixture_tx(&f["transactions"][1]);
    let mut db = fixture_db(&f);
    let mut block = fixture_executor(&mut db, &f, 1_000_000, false);
    block.apply_pre_execution_changes().unwrap();
    let baseline = block.execute_transaction_without_commit(&tx).unwrap();
    let payer = baseline.eip8430.unwrap().payer;
    assert_ne!(payer, tx.signer());
    block.set_post_exec_mode(PostExecMode::Verify(PostExecPayload {
        version: 1,
        block_number: 1,
        gas_refund_entries: vec![SDMGasEntry { index: 0, gas_refund: 100 }],
    }));
    let adjusted = block.execute_transaction_without_commit(&tx).unwrap();
    let before = &baseline.inner.result.state;
    let after = &adjusted.inner.result.state;
    assert_eq!(adjusted.canonical_gas_used + 100, baseline.evm_gas_used);
    assert_eq!(after[&tx.signer()].info.balance, before[&tx.signer()].info.balance);
    assert_eq!(
        after[&payer].info.balance - before[&payer].info.balance,
        U256::from(100) * U256::from(tx.inner().effective_gas_price(Some(123)))
    );
}

// The fixture uses a complete, in-memory parent state with no backing trie.
fn fixture_state_root(db: &State<InMemoryDB>) -> B256 {
    state_root_unhashed(db.cache.accounts.iter().filter_map(|(address, cached)| {
        let account = cached.account.as_ref()?;
        let info = &account.info;
        let storage_root = storage_root_unhashed(
            account.storage.iter().filter(|(_, v)| !v.is_zero()).map(|(k, v)| ((*k).into(), *v)),
        );
        Some((
            *address,
            TrieAccount {
                nonce: info.nonce,
                balance: info.balance,
                code_hash: info.code_hash,
                storage_root,
            },
        ))
    }))
}

fn fixture_env(f: &Value, limit: u64, fork: ActivateAt) -> EvmEnv<OpSpecId, BlockEnv> {
    let spec = if f["timestamp"].as_u64().unwrap() >= fork.0 {
        OpSpecId::MANTLE_EIP8430_UPGRADE
    } else {
        OpSpecId::ARSIA
    };
    let mut cfg = CfgEnv::new_with_spec(spec);
    cfg.chain_id = f["chainId"].as_u64().unwrap();
    let block = BlockEnv {
        number: U256::from(f["blockNumber"].as_u64().unwrap()),
        gas_limit: limit,
        timestamp: U256::from(f["timestamp"].as_u64().unwrap()),
        basefee: f["baseFee"].as_u64().unwrap(),
        beneficiary: f["beneficiary"].as_str().unwrap().parse().unwrap(),
        ..Default::default()
    };
    EvmEnv { cfg_env: cfg, block_env: block }
}
