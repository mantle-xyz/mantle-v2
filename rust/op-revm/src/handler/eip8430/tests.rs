use super::*;
use crate::{
    DefaultOp, OpBuilder, OpSpecId, OpTransaction,
    api::{default_ctx::OpContext, exec::OpError},
    transaction::eip8430::{authorization_count::STRICT, eip8430_base_env},
};
use alloy_eips::Decodable2718;
use op_alloy_consensus::OpTxEnvelope;
use revm::{
    Context, ExecuteEvm,
    context_interface::{ContextTr, result::EVMError},
    database::InMemoryDB,
    inspector::{InspectEvm, NoOpInspector},
    primitives::Bytes,
    state::AccountInfo,
};
use serde_json::Value;
use std::sync::Arc;

const BLOCK_TIME: u64 = 1_800_000_000;
type TestCtx = OpContext<InMemoryDB>;
type TestError = OpError<TestCtx>;
const BALANCE: u64 = 1_000_000_000_000_000;

pub(super) fn vectors() -> Vec<Value> {
    let v: Value =
        serde_json::from_str(include_str!("../../../../op-alloy/testdata/eip8430/v1.json"))
            .unwrap();
    v["transactions"].as_array().unwrap().clone()
}

pub(super) fn context(v: &Value) -> TestCtx {
    let raw: Bytes = v["raw"].as_str().unwrap().parse().unwrap();
    let OpTxEnvelope::Eip8430(tx) = OpTxEnvelope::decode_2718_exact(&raw).unwrap() else {
        panic!("expected 0x79")
    };
    let body = tx.body();
    let sender: Address = v["resolvedSender"].as_str().unwrap().parse().unwrap();
    let payer: Address = v["resolvedPayer"].as_str().unwrap().parse().unwrap();
    let mut db = InMemoryDB::default();
    let old_code = Bytecode::new_eip7702(Address::repeat_byte(0x44));
    db.insert_account_info(sender, AccountInfo::default().with_code(old_code));
    let mut payer_info = db.load_account(payer).unwrap().info.clone();
    payer_info.balance = U256::from(BALANCE);
    db.insert_account_info(payer, payer_info);
    if body.nonce_key != U256::ZERO && body.nonce_key != U256::MAX {
        db.insert_account_storage(
            manager::ADDRESS,
            manager::nonce_slot(sender, body.nonce_key).into(),
            U256::from(body.nonce_sequence),
        )
        .unwrap();
    }
    let chain_id = body.chain_id;
    let tx = OpTransaction {
        base: eip8430_base_env(body, sender),
        eip8430: Some(Arc::new(Eip8430TxParts::Signed(tx))),
        enveloped_tx: Some(raw),
        deposit: Default::default(),
    };
    Context::op()
        .with_db(db)
        .with_tx(tx)
        .modify_cfg_chained(|cfg| {
            cfg.chain_id = chain_id;
            cfg.set_spec_and_mainnet_gas_params(OpSpecId::MANTLE_EIP8430_UPGRADE);
        })
        .modify_block_chained(|block| {
            block.timestamp = U256::from(BLOCK_TIME);
            block.basefee = 123;
        })
}

fn read(ctx: &mut TestCtx, slot: B256) -> U256 {
    ctx.journal_mut().load_account(manager::ADDRESS).unwrap();
    ctx.journal_mut().sload(manager::ADDRESS, slot.into()).unwrap().data
}

fn validate(ctx: &mut TestCtx) -> Result<InitialAndFloorGas, TestError> {
    validate_env::<_, TestError>(ctx, Eip8430ExecutionMode::Consensus)?;
    let gas = initial_gas::<_, TestError>(ctx)?;
    precharge::<_, TestError>(ctx, Eip8430ExecutionMode::Consensus)?;
    Ok(gas)
}

#[test]
fn signed_matrix_precharge_nonce_delegation_and_discard() {
    let vectors = vectors();
    assert_eq!(vectors.len(), 12);
    for v in &vectors {
        let mut ctx = context(v);
        let sender = ctx.tx.caller();
        let payer: Address = v["resolvedPayer"].as_str().unwrap().parse().unwrap();
        let body = body(&ctx.tx).unwrap().clone();
        let gas = validate(&mut ctx).unwrap();
        let expected = &v["gas"];
        let auth = expected["payerAuth"].as_u64().unwrap();
        assert_eq!(gas.initial_regular_gas, expected["senderIntrinsic"].as_u64().unwrap() + auth);
        assert_eq!(gas.floor_gas, expected["senderFloor"].as_u64().unwrap() + auth);
        let debit =
            U256::from(expected["effectiveGasLimit"].as_u64().unwrap()) * U256::from(1_000_123);
        assert_eq!(
            ctx.journal_mut().load_account(payer).unwrap().data.info.balance,
            U256::from(BALANCE) - debit
        );
        if sender != payer {
            assert_eq!(
                ctx.journal_mut().load_account(sender).unwrap().data.info.balance,
                U256::ZERO
            );
        }

        let _runtime = ctx.journal_mut().checkpoint();
        apply::<_, TestError>(&mut ctx).unwrap();
        ctx.journal_mut().checkpoint_commit();
        assert_eq!(
            ctx.journal_mut().tload(TX_CONTEXT, U256::ZERO),
            U256::from_be_slice(sender.as_slice())
        );
        assert_eq!(
            ctx.journal_mut().tload(TX_CONTEXT, U256::ONE),
            U256::from_be_slice(payer.as_slice())
        );
        if let Some(AccountChange::Delegation { target }) = body.account_changes.first() {
            let account = ctx.journal_mut().load_account_with_code_mut(sender).unwrap().data;
            let code = account.code().unwrap();
            if target.is_zero() {
                assert!(code.is_empty());
            } else {
                assert_eq!(code.eip7702_address(), Some(*target));
            }
            assert_eq!(*account.code_hash(), code.hash_slow());
        }
        // A phase checkpoint cannot undo the protocol transitions that precede it.
        let phase = ctx.journal_mut().checkpoint();
        ctx.journal_mut().load_account_mut(sender).unwrap().data.set_nonce(99);
        ctx.journal_mut().checkpoint_revert(phase);
        let account_nonce = ctx.journal_mut().load_account(sender).unwrap().data.info.nonce;
        assert_eq!(account_nonce, u64::from(body.nonce_key.is_zero()));
        match body.nonce_key {
            U256::MAX => {
                let id = body.replay_id(sender).unwrap();
                assert_eq!(read(&mut ctx, manager::ring_slot(0)), U256::from_be_bytes(id.0));
                assert_eq!(
                    read(&mut ctx, manager::seen_slot(id)),
                    U256::from((BLOCK_TIME + 15) * 1000)
                );
                assert_eq!(read(&mut ctx, manager::POINTER_SLOT), U256::ONE);
            }
            U256::ZERO => {}
            key => assert_eq!(
                read(&mut ctx, manager::nonce_slot(sender, key)),
                U256::from(body.nonce_sequence + 1)
            ),
        }

        ctx.journal_mut().discard_tx();
        assert_eq!(
            ctx.journal_mut().load_account(payer).unwrap().data.info.balance,
            U256::from(BALANCE)
        );
        let account = ctx.journal_mut().load_account_with_code_mut(sender).unwrap().data;
        assert_eq!(account.nonce(), 0);
        assert_eq!(account.code().unwrap().eip7702_address(), Some(Address::repeat_byte(0x44)));
        assert_eq!(ctx.journal_mut().tload(TX_CONTEXT, U256::ONE), U256::ZERO);
        if let Some(id) = body.replay_id(sender) {
            assert_eq!(read(&mut ctx, manager::seen_slot(id)), U256::ZERO);
            assert_eq!(read(&mut ctx, manager::ring_slot(0)), U256::ZERO);
            assert_eq!(read(&mut ctx, manager::POINTER_SLOT), U256::ZERO);
        } else if !body.nonce_key.is_zero() {
            assert_eq!(
                read(&mut ctx, manager::nonce_slot(sender, body.nonce_key)),
                U256::from(body.nonce_sequence)
            );
        }
    }
}

#[test]
fn ring_rejects_live_entries_and_reclaims_at_expiry() {
    let v = vectors().into_iter().find(|v| v["id"] == "BM").unwrap();
    let ctx = context(&v);
    let id = body(&ctx.tx).unwrap().replay_id(ctx.tx.caller()).unwrap();
    let old = B256::repeat_byte(0xab);
    let index = manager::RING_CAPACITY - 1;
    let now = U256::from(BLOCK_TIME * 1000);
    for (slot, expected) in [
        (manager::seen_slot(id), "unexpired EIP-8430 replay ID"),
        (manager::seen_slot(old), "EIP-8430 replay ring entry is still live"),
    ] {
        let mut ctx = context(&v);
        let db = ctx.journal_mut().db_mut();
        db.insert_account_storage(
            manager::ADDRESS,
            manager::POINTER_SLOT.into(),
            U256::from(index),
        )
        .unwrap();
        db.insert_account_storage(manager::ADDRESS, manager::ring_slot(index).into(), old.into())
            .unwrap();
        db.insert_account_storage(manager::ADDRESS, slot.into(), now + U256::ONE).unwrap();
        assert_eq!(
            validate(&mut ctx).unwrap_err(),
            EVMError::Transaction(replay_rejected(expected))
        );
        assert_eq!(read(&mut ctx, manager::POINTER_SLOT), U256::from(index));
        assert_eq!(read(&mut ctx, manager::ring_slot(index)), U256::from_be_bytes(old.0));
    }
    let mut ctx = ctx;
    let db = ctx.journal_mut().db_mut();
    db.insert_account_storage(manager::ADDRESS, manager::POINTER_SLOT.into(), U256::from(index))
        .unwrap();
    db.insert_account_storage(manager::ADDRESS, manager::ring_slot(index).into(), old.into())
        .unwrap();
    db.insert_account_storage(manager::ADDRESS, manager::seen_slot(old).into(), now).unwrap();
    validate(&mut ctx).unwrap();
    apply::<_, TestError>(&mut ctx).unwrap();
    assert_eq!(read(&mut ctx, manager::ring_slot(index)), U256::from_be_bytes(id.0));
    assert_eq!(read(&mut ctx, manager::seen_slot(old)), U256::ZERO);
    assert_eq!(read(&mut ctx, manager::POINTER_SLOT), U256::ZERO);
    ctx.journal_mut().discard_tx();
    assert_eq!(read(&mut ctx, manager::ring_slot(index)), U256::from_be_bytes(old.0));
    assert_eq!(read(&mut ctx, manager::seen_slot(old)), now);
    assert_eq!(read(&mut ctx, manager::POINTER_SLOT), U256::from(index));
}

#[test]
fn both_execution_paths_bind_once_and_charge_for_a_reverted_call() {
    let v = vectors().into_iter().find(|v| v["id"] == "D0").unwrap();
    let ctx = context(&v);
    let tx = ctx.tx.clone();
    let payer: Address = v["resolvedPayer"].as_str().unwrap().parse().unwrap();
    for inspect in [false, true] {
        let mut evm = ctx.clone().build_op_with_inspector(NoOpInspector {});
        STRICT.with(|count| count.set(0));
        let result =
            if inspect { evm.inspect_one_tx(tx.clone()) } else { evm.transact_one(tx.clone()) }
                .unwrap();
        assert!(!result.is_success()); // The distinct sender cannot cover call.value.
        STRICT.with(|count| assert_eq!(count.get(), 1));
        let ctx = &mut evm.0.ctx;
        assert!(ctx.chain.eip8430.is_none());
        assert_eq!(
            ctx.journal_mut().load_account(payer).unwrap().data.info.balance,
            U256::from(BALANCE) - U256::from(result.tx_gas_used()) * U256::from(1_000_123u64)
        );
        let sender = ctx.journal_mut().load_account_with_code_mut(tx.caller()).unwrap().data;
        assert_eq!(sender.nonce(), 1);
        assert!(sender.code().unwrap().is_empty());
    }
}

#[test]
fn fee_bound_and_sender_code_rejections_precede_protocol_writes() {
    let v = vectors().into_iter().find(|v| v["id"] == "D0").unwrap();
    let payer: Address = v["resolvedPayer"].as_str().unwrap().parse().unwrap();
    let mut ctx = context(&v);
    let limit = U256::from(ctx.tx.gas_limit());
    let cap = limit * U256::from(ctx.tx.max_fee_per_gas());
    let sender = ctx.tx.caller();
    // Fix the L1 data and operator fees independently of the sender's gas budget.
    ctx.chain.l2_block = Some(ctx.block.number);
    ctx.chain.tx_l1_cost = Some(U256::from(29));
    ctx.chain.operator_fee_constant = Some(U256::from(17));
    ctx.chain.operator_fee_scalar = Some(U256::ZERO);
    let required = cap + U256::from(46);
    let balance = required - U256::ONE;
    ctx.journal_mut().db_mut().load_account(payer).unwrap().info.balance = balance;
    assert_eq!(
        validate(&mut ctx).unwrap_err(),
        EVMError::Transaction(OpTransactionError::Base(InvalidTransaction::LackOfFundForMaxFee {
            fee: Box::new(required),
            balance: Box::new(balance)
        }))
    );
    assert_eq!(ctx.journal_mut().load_account(payer).unwrap().data.info.balance, balance);
    assert_eq!(ctx.journal_mut().load_account(sender).unwrap().data.info.nonce, 0);

    let mut ctx = context(&v);
    ctx.journal_mut().db_mut().insert_account_info(
        sender,
        AccountInfo::default().with_code(Bytecode::new_raw(Bytes::from_static(&[0x60, 0x00]))),
    );
    assert_eq!(
        validate(&mut ctx).unwrap_err(),
        EVMError::Transaction(OpTransactionError::Eip8430DelegationRule(
            "EIP-8430 delegation requires empty or delegated sender code".into()
        ))
    );
    assert_eq!(
        ctx.journal_mut().load_account(payer).unwrap().data.info.balance,
        U256::from(BALANCE)
    );
}

#[test]
fn simulation_can_skip_sequence_equality_and_never_charges_an_unknown_payer() {
    let v = vectors().into_iter().find(|v| v["id"] == "B7").unwrap();
    let mut ctx = context(&v);
    let sender = ctx.tx.caller();
    let body = body(&ctx.tx).unwrap().clone();
    let slot = manager::nonce_slot(sender, body.nonce_key);
    ctx.journal_mut()
        .db_mut()
        .insert_account_storage(manager::ADDRESS, slot.into(), U256::from(41))
        .unwrap();
    ctx.tx.eip8430 = Some(Arc::new(Eip8430TxParts::Simulation {
        body,
        sender,
        payer: Eip8430SimulationPayer::Unspecified,
    }));
    let mode = Eip8430ExecutionMode::RpcSimulation;
    validate_env::<_, TestError>(&mut ctx, mode).unwrap();
    initial_gas::<_, TestError>(&mut ctx).unwrap();
    assert_eq!(
        precharge::<_, TestError>(&mut ctx, mode).unwrap_err(),
        EVMError::Transaction(OpTransactionError::Base(InvalidTransaction::NonceTooLow {
            tx: 0,
            state: 41
        }))
    );
    ctx.cfg.disable_nonce_check = true;
    precharge::<_, TestError>(&mut ctx, mode).unwrap();
    apply::<_, TestError>(&mut ctx).unwrap();
    assert_eq!(read(&mut ctx, slot), U256::from(42));
    let placeholder = Eip8430SimulationPayer::Unspecified.address();
    assert_eq!(
        ctx.journal_mut().tload(TX_CONTEXT, U256::ONE),
        U256::from_be_slice(placeholder.as_slice())
    );
    assert_eq!(ctx.journal_mut().load_account(placeholder).unwrap().data.info.balance, U256::ZERO);
    assert_eq!(ctx.journal_mut().load_account(sender).unwrap().data.info.nonce, 0);
}

#[derive(Debug, PartialEq, Eq, thiserror::Error)]
#[error("storage unavailable")]
pub(super) struct ReadFault;
impl revm::database_interface::DBErrorMarker for ReadFault {}

pub(super) struct FaultDB(pub InMemoryDB, pub Address, pub U256);

impl Database for FaultDB {
    type Error = ReadFault;

    fn basic(&mut self, address: Address) -> Result<Option<AccountInfo>, ReadFault> {
        Ok(self.0.basic(address).unwrap())
    }

    fn code_by_hash(&mut self, hash: B256) -> Result<Bytecode, ReadFault> {
        Ok(self.0.code_by_hash(hash).unwrap())
    }

    fn storage(&mut self, address: Address, key: U256) -> Result<U256, ReadFault> {
        if address == self.1 && key == self.2 {
            return Err(ReadFault);
        }
        Ok(self.0.storage(address, key).unwrap())
    }

    fn block_hash(&mut self, number: u64) -> Result<B256, ReadFault> {
        Ok(self.0.block_hash(number).unwrap())
    }
}
#[test]
fn replay_ring_read_fault_propagates_as_a_database_error() {
    let v = vectors().into_iter().find(|v| v["id"] == "BM").unwrap();
    let mut ctx = context(&v);
    let payer: Address = v["resolvedPayer"].as_str().unwrap().parse().unwrap();
    let db =
        FaultDB(ctx.journal_mut().db_mut().clone(), manager::ADDRESS, manager::ring_slot(0).into());
    let tx = ctx.tx.clone();
    let mut evm = ctx.with_db(db).build_op();
    assert_eq!(evm.transact_one(tx).unwrap_err(), EVMError::Database(ReadFault));
    assert!(evm.0.ctx.chain.eip8430.is_none());
    assert_eq!(
        evm.0.ctx.journal_mut().load_account(payer).unwrap().data.info.balance,
        U256::from(BALANCE)
    );
}

#[test]
fn p0_settlements_match_payer_and_all_four_recipients() {
    use crate::{
        constants::{BASE_FEE_RECIPIENT, L1_FEE_RECIPIENT, OPERATOR_FEE_RECIPIENT},
        handler::OpHandler,
    };
    use revm::{
        handler::{EthFrame, FrameResult, Handler},
        interpreter::{
            CallOutcome, Gas, InstructionResult, InterpreterResult, interpreter::EthInterpreter,
        },
    };
    let fixtures: Value =
        serde_json::from_str(include_str!("../../../../op-alloy/testdata/eip8430/v1.json"))
            .unwrap();
    let v = vectors().into_iter().find(|v| v["id"] == "D0").unwrap();
    for case in fixtures["settlements"].as_array().unwrap() {
        let n = |k: &str| case[k].as_u64().unwrap();
        let expected = |k: &str| case["expected"][k].as_u64().unwrap();
        let mut ctx = context(&v);
        let sender = ctx.tx.caller();
        let payer: Address = v["resolvedPayer"].as_str().unwrap().parse().unwrap();
        let body = TxEip8430 {
            gas_limit: n("gasLimit"),
            max_fee_per_gas: n("feeCap").into(),
            max_priority_fee_per_gas: n("tipCap").into(),
            ..body(&ctx.tx).unwrap().clone()
        };
        ctx.tx.base = eip8430_base_env(&body, sender);
        ctx.tx.eip8430 = Some(Arc::new(Eip8430TxParts::Simulation {
            body,
            sender,
            payer: Eip8430SimulationPayer::Known(payer),
        }));
        ctx.block.basefee = n("baseFee");
        ctx.chain.l2_block = Some(ctx.block.number);
        ctx.chain.tx_l1_cost = Some(U256::from(n("l1Fee")));
        ctx.chain.operator_fee_constant = Some(U256::from(n("operatorConstant")));
        ctx.chain.operator_fee_scalar = Some(U256::from(n("operatorScalar")));
        let mode = Eip8430ExecutionMode::RpcSimulation;
        validate_env::<_, TestError>(&mut ctx, mode).unwrap();
        precharge::<_, TestError>(&mut ctx, mode).unwrap();
        let balance = |ctx: &mut TestCtx, address| {
            ctx.journal_mut().load_account(address).unwrap().info.balance
        };
        assert_eq!(balance(&mut ctx, payer), U256::from(BALANCE - expected("payerPrecharge")));
        let mut gas = Gas::new(expected("effectiveGasLimit"));
        gas.set_spent(
            n("senderIntrinsic") +
                n("payerAuthCost") +
                case["phaseGasSpent"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .map(|v| v.as_u64().unwrap())
                    .sum::<u64>(),
        );
        let committed = n("committedPhases") as usize;
        gas.set_refund(
            case["phaseRefundCounters"]
                .as_array()
                .unwrap()
                .iter()
                .take(committed)
                .map(|v| v.as_i64().unwrap())
                .sum::<i64>(),
        );
        let status = if committed == case["phaseGasSpent"].as_array().unwrap().len() {
            InstructionResult::Return
        } else {
            InstructionResult::Revert
        };
        let mut frame = FrameResult::Call(CallOutcome::new(
            InterpreterResult::new(status, Bytes::new(), gas),
            0..0,
        ));
        let mut evm = crate::OpEvm::new_rpc_simulation(ctx, NoOpInspector {});
        let handler = OpHandler::<_, TestError, EthFrame<EthInterpreter>>::for_mode(mode);
        let gas = handler
            .post_execution(
                &mut evm,
                &mut frame,
                InitialAndFloorGas::new(
                    n("senderIntrinsic") + n("payerAuthCost"),
                    n("senderFloor") + n("payerAuthCost"),
                ),
                0,
            )
            .unwrap();
        assert_eq!(gas.tx_gas_used(), expected("gasUsed"));
        assert_eq!(gas.inner_refunded(), expected("refundGas"));
        let ctx = &mut evm.0.ctx;
        let beneficiary = ctx.block.beneficiary;
        for (addr, field) in [
            (beneficiary, "beneficiary"),
            (BASE_FEE_RECIPIENT, "baseFeeVault"),
            (L1_FEE_RECIPIENT, "l1FeeVault"),
            (OPERATOR_FEE_RECIPIENT, "operatorFeeVault"),
        ] {
            assert_eq!(balance(ctx, addr), U256::from(expected(field)));
        }
        assert_eq!(balance(ctx, payer), U256::from(BALANCE - expected("payerNetCost")));
        assert_eq!(balance(ctx, sender), U256::ZERO);
    }
}

#[test]
fn rejections_use_variants_the_rpc_layer_can_map() {
    let v = vectors().into_iter().find(|v| v["id"] == "BM").unwrap();
    let reject = |modify: &dyn Fn(&mut TestCtx)| {
        let mut ctx = context(&v);
        modify(&mut ctx);
        let EVMError::Transaction(error) = validate(&mut ctx).unwrap_err() else {
            panic!("expected a transaction error")
        };
        error
    };
    assert_eq!(
        reject(&|ctx| ctx.cfg.chain_id += 1),
        OpTransactionError::Eip8430ProtocolRule(ProtocolError::ChainId.to_string())
    );
    assert_eq!(
        reject(&|ctx| ctx.block.basefee = u64::MAX),
        OpTransactionError::Eip8430ProtocolRule(ProtocolError::FeeCapBelowBaseFee.to_string())
    );
    // A nonce-free transaction is only valid within 30 seconds of its expiry.
    assert_eq!(
        reject(&|ctx| ctx.block.timestamp = U256::ZERO),
        OpTransactionError::Eip8430OutsideValidityWindow
    );
    assert_eq!(
        OpTransactionError::from(ProtocolError::DelegationNonce),
        OpTransactionError::Eip8430DelegationRule(ProtocolError::DelegationNonce.to_string())
    );
    // The Display text is unchanged from the single string variant it replaces.
    assert_eq!(
        OpTransactionError::Eip8430OutsideValidityWindow.to_string(),
        "outside the EIP-8430 validity window"
    );
}
