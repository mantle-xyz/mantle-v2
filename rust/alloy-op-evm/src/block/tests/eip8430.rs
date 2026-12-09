//! Native AA pre-block state roots for activation, replay and repeated empty blocks.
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
    fn is_mantle_aa_active_at_timestamp(&self, timestamp: u64) -> bool {
        timestamp >= self.0
    }
}
fn empty_block(db: &mut State<InMemoryDB>, fork: ActivateAt, time: u64) {
    let spec = if time >= fork.0 { OpSpecId::MANTLE_AA } else { OpSpecId::ARSIA };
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
        let mut roots = Vec::new();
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
                    let leaf = TrieAccount {
                        nonce: account.nonce,
                        balance: account.balance,
                        code_hash: account.code_hash,
                        storage_root: storage_root_unhashed([(slot.into(), state_value)]),
                    };
                    roots.push(state_root_unhashed([(NONCE_MANAGER, leaf)]));
                }
            }
        }
        assert!(roots.windows(2).all(|pair| pair[0] == pair[1]));
    }
    let mut db = State::builder().with_database(InMemoryDB::default()).build();
    empty_block(&mut db, ActivateAt(0), 1);
    assert_eq!(db.basic(NONCE_MANAGER).unwrap().unwrap().code_hash, stub_hash);
}
