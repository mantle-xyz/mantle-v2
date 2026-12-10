use super::*;
use crate::{
    DefaultOp, OpSpecId, OpTransaction,
    api::{default_ctx::OpContext, exec::OpError},
    handler::OpHandler,
    transaction::{Eip8430SimulationPayer, eip8430::eip8430_base_env},
};
use op_alloy_consensus::{TxEip8430, transaction::eip8430::Payer};
use revm::{
    Context,
    context_interface::JournalTr,
    database::InMemoryDB,
    handler::{EthFrame, Handler},
    inspector::{Inspector, InspectorHandler},
    interpreter::interpreter::EthInterpreter,
    primitives::{Log, U256, bytes},
    state::{AccountInfo, EvmState},
};
use std::{sync::Arc, vec, vec::Vec};

type TestCtx = OpContext<InMemoryDB>;
type TestError = OpError<TestCtx>;
const SENDER: Address = Address::repeat_byte(0x11);
const A: Address = Address::repeat_byte(0xaa);
const B: Address = Address::repeat_byte(0xbb);
const C: Address = Address::repeat_byte(0xcc);
const D: Address = Address::repeat_byte(0xdd);

fn call(to: Address) -> Call {
    Call { to, value: U256::ZERO, data: Bytes::new() }
}

fn fixture(phases: Vec<Vec<Call>>, contracts: &[(Address, Bytes)]) -> TestCtx {
    let body = TxEip8430 {
        chain_id: 1,
        gas_limit: 500_000,
        payer: Payer::Open,
        calls: phases.try_into().unwrap(),
        ..Default::default()
    };
    let tx = OpTransaction {
        base: eip8430_base_env(&body, SENDER),
        eip8430: Some(Arc::new(Eip8430TxParts::Simulation {
            body,
            sender: SENDER,
            payer: Eip8430SimulationPayer::Unspecified,
        })),
        enveloped_tx: Some(Bytes::from_static(&[0x79])),
        deposit: Default::default(),
    };
    let mut db = InMemoryDB::default();
    db.insert_account_info(SENDER, AccountInfo { balance: U256::from(10), ..Default::default() });
    for (target, code) in contracts {
        db.insert_account_info(
            *target,
            AccountInfo::default().with_code(Bytecode::new_raw(code.clone())),
        );
    }
    Context::op().with_db(db).with_tx(tx).modify_cfg_chained(|cfg| {
        cfg.set_spec_and_mainnet_gas_params(OpSpecId::MANTLE_EIP8430_UPGRADE)
    })
}

#[derive(Default)]
struct CallTrace(Vec<(Address, Address, usize)>);

impl Inspector<TestCtx> for CallTrace {
    fn call(&mut self, ctx: &mut TestCtx, inputs: &mut CallInputs) -> Option<CallOutcome> {
        self.0.push((inputs.caller, inputs.target_address, ctx.journal().depth()));
        None
    }
}

#[derive(Debug, PartialEq, Eq)]
struct Run {
    result: InterpreterResult,
    phases: u64,
    runtime_spent: u64,
    logs: Vec<Log>,
    transient: [U256; 2],
    state: EvmState,
}

fn run(ctx: TestCtx, inspect: bool, pool: Option<u64>) -> (Run, CallTrace) {
    use crate::OpBuilder;
    let mut evm = match ctx.tx.eip8430_input().unwrap() {
        Eip8430TxParts::Signed(_) => ctx.build_op_with_inspector(CallTrace::default()),
        Eip8430TxParts::Simulation { .. } => {
            crate::OpEvm::new_rpc_simulation(ctx, CallTrace::default())
        }
    };
    let mut handler =
        OpHandler::<_, TestError, EthFrame<EthInterpreter>>::for_mode(evm.eip8430_execution_mode());
    let intrinsic = handler.validate(&mut evm).unwrap();
    let mut gas = handler.tx_gas(&mut evm, &intrinsic);
    if let Some(pool) = pool {
        gas.set_remaining(pool);
    }
    let start = gas.remaining();
    let pre = handler.pre_execution(&mut evm, &mut gas).unwrap().unwrap();
    assert_eq!(pre.eip7702_refund, 0);
    let frame = if inspect {
        handler.inspect_execution(&mut evm, pre.checkpoint, &mut gas)
    } else {
        handler.execution(&mut evm, pre.checkpoint, &mut gas)
    }
    .unwrap()
    .unwrap();
    let ctx = &mut evm.0.ctx;
    let result = frame.into_interpreter_result();
    assert_eq!(result.gas.remaining(), gas.remaining());
    assert_eq!(ctx.journal().depth(), 0);
    let run = Run {
        result,
        phases: ctx.chain.eip8430.unwrap().committed_phases.unwrap(),
        runtime_spent: start - gas.remaining(),
        logs: ctx.journal().logs().to_vec(),
        transient: [ctx.journal_mut().tload(A, U256::ZERO), ctx.journal_mut().tload(B, U256::ZERO)],
        state: ctx.journal_mut().finalize(),
    };
    (run, evm.0.inspector)
}

fn both(ctx: TestCtx, pool: Option<u64>) -> (Run, CallTrace) {
    let (plain, no_trace) = run(ctx.clone(), false, pool);
    assert!(no_trace.0.is_empty());
    let (traced, trace) = run(ctx, true, pool);
    assert_eq!(plain, traced);
    (plain, trace)
}

#[test]
fn revert_keeps_only_completed_phase_storage_transfers_logs_and_refunds() {
    // Clear persistent slot 0, set transient slot 0 to 1, then emit LOG0.
    let write = bytes!("5f5f5560015f5d5f5fa000");
    let revert = bytes!("602a5f5360015ffd");
    let transfer = |to| Call { value: U256::ONE, ..call(to) };
    let mut ctx = fixture(
        vec![vec![transfer(A)], vec![transfer(B), call(C)], vec![call(D)]],
        &[(A, write.clone()), (B, write), (C, revert)],
    );
    for target in [A, B] {
        ctx.journal_mut().db_mut().insert_account_storage(target, U256::ZERO, U256::ONE).unwrap();
    }
    let (run, trace) = both(ctx, None);
    assert_eq!(run.result.result, InstructionResult::Revert);
    assert_eq!(run.result.output, bytes!("2a"));
    assert_eq!(run.phases, 1);
    assert_eq!(run.transient, [U256::ONE, U256::ZERO]);
    assert_eq!(run.logs.len(), 1);
    assert_eq!(run.logs[0].address, A);
    assert_eq!(run.result.gas.refunded(), 4_800);
    assert_eq!(run.state[&SENDER].info.nonce, 1);
    assert_eq!(run.state[&SENDER].info.balance, U256::from(9));
    assert_eq!(run.state[&A].info.balance, U256::ONE);
    assert_eq!(run.state[&A].storage[&U256::ZERO].present_value, U256::ZERO);
    if let Some(b) = run.state.get(&B) {
        assert_eq!(b.info.balance, U256::ZERO);
        assert!(b.storage.values().all(|slot| !slot.is_changed()));
    }
    assert_eq!(trace.0, vec![(SENDER, A, 1), (SENDER, B, 1), (SENDER, C, 1)]);
}

#[test]
fn empty_phases_and_target_access_costs() {
    for count in [0, 1, 1024] {
        let (run, trace) = both(fixture(vec![vec![]; count], &[]), None);
        assert_eq!(run.phases, count as u64);
        assert_eq!(run.result.result, InstructionResult::Return);
        assert_eq!(run.runtime_spent, 0);
        assert!(trace.0.is_empty());
    }
    let (run, _) = both(fixture(vec![vec![], vec![call(A), call(B), call(A)]], &[]), None);
    assert_eq!(run.runtime_spent, 2600 + 100);
    assert_eq!(run.phases, 2);
}

#[test]
fn delegated_code_runs_at_called_address_and_charges_delegate_access() {
    // Store CALLER in slot 0, return ADDRESS.
    let mut ctx =
        fixture(vec![vec![call(A)], vec![call(A)]], &[(B, bytes!("335f55305f5260205ff3"))]);
    ctx.journal_mut()
        .db_mut()
        .insert_account_info(A, AccountInfo::default().with_code(Bytecode::new_eip7702(B)));
    let (run, _) = both(ctx, None);
    assert_eq!(run.result.output.as_ref(), A.into_word().as_slice());
    assert_eq!(
        run.state[&A].storage[&U256::ZERO].present_value,
        U256::from_be_slice(SENDER.as_slice())
    );
    assert!(run.state[&B].storage.is_empty());
    let mut ctx = fixture(vec![vec![call(A), call(A)]], &[]);
    ctx.journal_mut()
        .db_mut()
        .insert_account_info(A, AccountInfo::default().with_code(Bytecode::new_eip7702(B)));
    assert_eq!(both(ctx, None).0.runtime_spent, 2600 + 100 + 100);
}

#[test]
fn dispatch_shortfall_revert_and_halt_charge_different_amounts() {
    let transfer = |to, n| Call { value: U256::from(n), ..call(to) };
    for (operations, pool, spent) in [
        (vec![call(A), call(B)], 2_599, 0),
        (vec![call(A), transfer(B, 1u64)], 27_599, 2_600),
        (vec![transfer(B, 11)], 30_000, 0),
    ] {
        let (run, _) = both(fixture(vec![operations], &[]), Some(pool));
        assert_eq!(
            (run.phases, run.runtime_spent, run.result.result),
            (0, spent, InstructionResult::Revert)
        );
    }
    let (run, _) = both(fixture(vec![vec![transfer(B, 1)]], &[]), Some(25_000));
    assert_eq!((run.phases, run.runtime_spent), (1, 25_000));
    for (code, spent) in [(bytes!("5f5ffd"), 4), (bytes!("fe"), 1234)] {
        let (run, _) = both(fixture(vec![vec![call(A)]], &[(A, code)]), Some(1234));
        assert_eq!(
            (run.phases, run.runtime_spent, run.result.result),
            (0, spent, InstructionResult::Revert)
        );
    }
}

#[test]
fn separate_root_memory_and_nested_call_depth() {
    // A makes a nested CALL to C, then leaves 0x42 in its own memory.
    let mut code = vec![0x5f, 0x5f, 0x5f, 0x5f, 0x5f, 0x73];
    code.extend_from_slice(C.as_slice());
    code.extend_from_slice(&[0x5a, 0xf1, 0x50, 0x60, 0x42, 0x5f, 0x53, 0x00]);
    // B returns a previously untouched word.
    let (run, trace) = both(
        fixture(vec![vec![call(A), call(B)]], &[(A, code.into()), (B, bytes!("60205ff3"))]),
        None,
    );
    assert_eq!(run.phases, 1);
    assert_eq!(run.result.output.as_ref(), &[0; 32]);
    assert_eq!(trace.0, vec![(SENDER, A, 1), (A, C, 2), (SENDER, B, 1)]);
}

#[test]
fn signed_refund_counters_cancel_across_successful_phases() {
    // Store the calldata word in slot 0. Clear an original value of 1, then set it to 2.
    let mut data = [0u8; 32];
    data[31] = 2;
    let second = Call { data: Bytes::copy_from_slice(&data), ..call(A) };
    let mut ctx = fixture(vec![vec![call(A)], vec![second]], &[(A, bytes!("5f355f5500"))]);
    ctx.journal_mut().db_mut().insert_account_storage(A, U256::ZERO, U256::ONE).unwrap();
    let (run, _) = both(ctx, None);
    assert_eq!(run.phases, 2);
    assert_eq!(run.result.gas.refunded(), 0);
    assert_eq!(run.state[&A].storage[&U256::ZERO].present_value, U256::from(2));
}

#[test]
fn later_database_fault_discards_prior_phase_and_precharge() {
    use crate::handler::eip8430::tests::{FaultDB, ReadFault};
    use revm::{ExecuteEvm, context_interface::result::EVMError, inspector::InspectEvm};

    #[derive(Default)]
    struct RootEvents(Vec<(Address, bool)>);
    impl Inspector<OpContext<FaultDB>> for RootEvents {
        fn call(
            &mut self,
            _: &mut OpContext<FaultDB>,
            inputs: &mut CallInputs,
        ) -> Option<CallOutcome> {
            self.0.push((inputs.target_address, true));
            if inputs.target_address == SENDER {
                // A synthetic call short circuit must not suppress the real frames.
                inputs.gas_limit = 0;
                return Some(CallOutcome::new_oog(0, 0..0, 0));
            }
            None
        }

        fn call_end(
            &mut self,
            ctx: &mut OpContext<FaultDB>,
            inputs: &CallInputs,
            _: &mut CallOutcome,
        ) {
            if inputs.target_address == SENDER {
                assert_eq!(ctx.journal().depth(), 0);
            }
            self.0.push((inputs.target_address, false));
        }
    }

    // Phase one writes storage and takes value. Phase two faults inside SLOAD.
    let transfer = Call { value: U256::ONE, ..call(A) };
    let mut ctx = fixture(
        vec![vec![transfer], vec![call(C)]],
        &[(A, bytes!("60015f5500")), (C, bytes!("5f5400"))],
    );
    let payer = Address::repeat_byte(0x22);
    let body = TxEip8430 {
        max_fee_per_gas: 3,
        max_priority_fee_per_gas: 1,
        ..super::super::body(&ctx.tx).unwrap().clone()
    };
    ctx.tx.base = eip8430_base_env(&body, SENDER);
    ctx.tx.eip8430 = Some(Arc::new(Eip8430TxParts::Simulation {
        body,
        sender: SENDER,
        payer: Eip8430SimulationPayer::Known(payer),
    }));
    let balance = U256::from(10_000_000);
    ctx.journal_mut()
        .db_mut()
        .insert_account_info(payer, AccountInfo { balance, ..Default::default() });
    for inspect in [false, true] {
        let db = FaultDB(ctx.journal_mut().db_mut().clone(), C, U256::ZERO);
        let mut evm =
            crate::OpEvm::new_rpc_simulation(ctx.clone().with_db(db), RootEvents::default());
        let result = if inspect {
            evm.inspect_one_tx(ctx.tx.clone())
        } else {
            evm.transact_one(ctx.tx.clone())
        };
        assert_eq!(result.unwrap_err(), EVMError::Database(ReadFault));
        if inspect {
            assert_eq!(
                evm.0.inspector.0,
                vec![(SENDER, true), (A, true), (A, false), (C, true), (C, false), (SENDER, false)]
            );
        }
        let ctx = &mut evm.0.ctx;
        assert!(ctx.chain.eip8430.is_none());
        let journal = ctx.journal_mut();
        assert_eq!(journal.depth(), 0);
        assert!(journal.logs().is_empty());
        assert_eq!(journal.load_account(payer).unwrap().info.balance, balance);
        let sender = &journal.load_account(SENDER).unwrap().data.info;
        assert_eq!((sender.nonce, sender.balance), (0, U256::from(10)));
        assert_eq!(journal.load_account(A).unwrap().info.balance, U256::ZERO);
        assert_eq!(journal.sload(A, U256::ZERO).unwrap().data, U256::ZERO);
    }
}

#[test]
fn later_phase_can_spend_value_received_by_sender_in_an_earlier_phase() {
    // CALL sends 1 wei back to CALLER. The next root then spends the sender's 11 wei.
    let fund = bytes!("5f5f5f5f6001335af100");
    let mut ctx =
        fixture(vec![vec![call(A)], vec![Call { value: U256::from(11), ..call(B) }]], &[(A, fund)]);
    ctx.journal_mut().db_mut().load_account(A).unwrap().info.balance = U256::ONE;
    let (run, _) = both(ctx, None);
    assert_eq!(run.phases, 2);
    assert_eq!(run.state[&SENDER].info.balance, U256::ZERO);
    assert_eq!(run.state[&B].info.balance, U256::from(11));
}

#[test]
fn p0_signed_matrix_runs_the_same_phases_with_and_without_inspection() {
    use crate::handler::eip8430::tests::{context, vectors};
    for vector in vectors() {
        let mut ctx = context(&vector);
        let sender: Address = vector["resolvedSender"].as_str().unwrap().parse().unwrap();
        // Fund the sender's value transfer independently of the four fee-payment modes.
        ctx.journal_mut().db_mut().load_account(sender).unwrap().info.balance += U256::from(42);
        let (run, trace) = both(ctx, None);
        let count = vector["body"]["calls"].as_array().unwrap().len();
        assert_eq!(run.phases, count as u64, "{}", vector["id"]);
        assert_eq!(run.result.result, InstructionResult::Return);
        assert_eq!(trace.0.len(), count);
        assert!(trace.0.iter().all(|(from, _, depth)| *from == sender && *depth == 1));
    }
}

fn simulation_tx(
    body: TxEip8430,
    payer: Address,
    fee_bytes: Bytes,
) -> OpTransaction<revm::context::TxEnv> {
    OpTransaction {
        base: eip8430_base_env(&body, SENDER),
        eip8430: Some(Arc::new(Eip8430TxParts::Simulation {
            body,
            sender: SENDER,
            payer: Eip8430SimulationPayer::Known(payer),
        })),
        enveloped_tx: Some(fee_bytes),
        deposit: Default::default(),
    }
}

#[test]
fn oracle_refresh_uses_committed_phases_and_prices_each_transaction_at_entry() {
    use crate::{L1BlockInfo, constants::*};
    use revm::{ExecuteEvm, inspector::NoOpInspector};
    let oracle = call(GAS_ORACLE_CONTRACT);
    let stop = call(C);
    let first_raw = bytes!("79010203");
    let second_raw: Bytes = (0..=255).collect::<Vec<u8>>().into();
    let spec = OpSpecId::MANTLE_EIP8430_UPGRADE;
    for (phases, completes, discard, hits_oracle, next_ratio) in [
        (vec![vec![], vec![oracle.clone()]], true, false, true, 3),
        (vec![vec![oracle.clone()], vec![stop.clone()]], false, false, true, 3),
        (vec![vec![oracle.clone(), stop.clone()]], false, false, true, 2),
        (vec![vec![stop], vec![oracle.clone()]], false, false, true, 2),
        (vec![vec![oracle]], true, true, true, 2),
        (vec![vec![call(A)]], true, false, false, 2),
    ] {
        let mut ctx =
            fixture(phases, &[(GAS_ORACLE_CONTRACT, bytes!("60035f5500")), (C, bytes!("5f5ffd"))]);
        let body = super::super::body(&ctx.tx).unwrap().clone();
        let db = ctx.journal_mut().db_mut();
        db.insert_account_info(
            B,
            AccountInfo { balance: U256::from(100_000_000_000u64), ..Default::default() },
        );
        db.insert_account_storage(GAS_ORACLE_CONTRACT, TOKEN_RATIO_SLOT, U256::from(2)).unwrap();
        db.insert_account_storage(L1_BLOCK_CONTRACT, L1_BASE_FEE_SLOT, U256::from(1_000_000))
            .unwrap();
        let mut scalars = [0; 32];
        scalars[BASE_FEE_SCALAR_OFFSET..BASE_FEE_SCALAR_OFFSET + 4]
            .copy_from_slice(&1_000_000u32.to_be_bytes());
        db.insert_account_storage(
            L1_BLOCK_CONTRACT,
            ECOTONE_L1_FEE_SCALARS_SLOT,
            U256::from_be_bytes(scalars),
        )
        .unwrap();
        let mut expected = L1BlockInfo::try_fetch(db, U256::ZERO, spec).unwrap();
        let first = expected.calculate_tx_l1_cost(&first_raw, spec);
        assert!(first > U256::ZERO);
        let next = TxEip8430 {
            calls: Default::default(),
            nonce_sequence: u64::from(!discard),
            ..body.clone()
        };
        let mut evm = crate::OpEvm::new_rpc_simulation(ctx, NoOpInspector {});
        let result = evm.transact_one(simulation_tx(body, B, first_raw.clone())).unwrap();
        assert_eq!(result.is_success(), completes);
        assert_eq!(evm.0.ctx.chain.token_ratio, U256::from(2));
        assert_eq!(evm.0.ctx.chain.l2_block.is_none(), hits_oracle);
        assert_eq!(
            evm.0.ctx.journal_mut().load_account(L1_FEE_RECIPIENT).unwrap().info.balance,
            first
        );
        if discard {
            let _ = evm.finalize();
        }
        expected.clear_tx_l1_cost();
        expected.token_ratio = U256::from(next_ratio);
        let second = expected.calculate_tx_l1_cost(&second_raw, spec);
        assert!(evm.transact_one(simulation_tx(next, B, second_raw.clone())).unwrap().is_success());
        assert_eq!(evm.0.ctx.chain.token_ratio, expected.token_ratio);
        assert_eq!(
            evm.finalize()[&L1_FEE_RECIPIENT].info.balance,
            second + if discard { U256::ZERO } else { first }
        );
    }
}

#[test]
fn nonce_getter_sees_the_increment_and_the_warm_protocol_slot() {
    use crate::precompiles::eip8430::{NONCE_MANAGER, getNonceCall};
    use alloy_sol_types::SolCall;
    let key = U256::from(7);
    let query = getNonceCall { account: SENDER, key }.abi_encode().into();
    let mut ctx = fixture(vec![vec![Call { data: query, ..call(NONCE_MANAGER) }]], &[]);
    let body = TxEip8430 { nonce_key: key, ..super::super::body(&ctx.tx).unwrap().clone() };
    ctx.tx = simulation_tx(body, B, bytes!("79"));
    let (run, _) = both(ctx, None);
    assert_eq!(run.runtime_spent, 118);
    assert_eq!(run.result.output.as_ref(), U256::ONE.to_be_bytes::<32>());
}

#[test]
fn delegated_precompile_opcodes_return_the_dispatch_error() {
    use crate::precompiles::eip8430::{DelegateCallNotAllowed, NONCE_MANAGER, TX_CONTEXT};
    use alloy_sol_types::SolError;
    use revm::bytecode::opcode::{CALLCODE, CALLVALUE, DELEGATECALL, GAS, PUSH20};

    for address in [NONCE_MANAGER, TX_CONTEXT] {
        for opcode in [DELEGATECALL, CALLCODE] {
            // Copy up to four bytes of returndata to memory[32..36], with empty input.
            let mut code = bytes!("600460205f5f").to_vec();
            if opcode == CALLCODE {
                code.push(CALLVALUE);
            }
            code.push(PUSH20);
            code.extend_from_slice(address.as_slice());
            code.extend_from_slice(&[GAS, opcode]);
            // Store the call's success flag at memory[0..32] and return both fields.
            code.extend_from_slice(&bytes!("5f5260245ff3"));
            let forwarder = Bytes::from(code);
            for value in [U256::ZERO, U256::ONE] {
                let ctx = fixture(vec![vec![Call { value, ..call(A) }]], &[(A, forwarder.clone())]);
                let (run, _) = both(ctx, None);
                assert!(run.result.result.is_ok());
                let (success, error) = run.result.output.split_at(32);
                assert_eq!(success, [0; 32]);
                assert_eq!(error, DelegateCallNotAllowed::SELECTOR);
            }
        }
    }
}

#[test]
fn direct_and_nested_context_getters_follow_the_current_transaction() {
    use crate::precompiles::eip8430::{
        TX_CONTEXT, getTransactionPayerCall, getTransactionSenderCall,
    };
    use alloy_sol_types::SolCall;
    use revm::{ExecuteEvm, context::TxEnv, inspector::NoOpInspector};
    for (selector, is_payer) in
        [(getTransactionSenderCall::SELECTOR, false), (getTransactionPayerCall::SELECTOR, true)]
    {
        // Forward the caller's four input bytes using STATICCALL and return the ABI word.
        let mut forward = bytes!("60045f5f3760205f60045f73").to_vec();
        forward.extend_from_slice(TX_CONTEXT.as_slice());
        forward.extend_from_slice(&bytes!("5afa5060205ff3"));
        let getter = |target| Call { data: Bytes::copy_from_slice(&selector), ..call(target) };
        let ctx =
            fixture(vec![vec![getter(TX_CONTEXT)]], &[(A, forward.into()), (C, bytes!("5f5ffd"))]);
        let base = super::super::body(&ctx.tx).unwrap().clone();
        let mut evm = crate::OpEvm::new_rpc_simulation(ctx, NoOpInspector {});
        for (sequence, target, payer) in [(0, TX_CONTEXT, B), (1, A, D)] {
            let body = TxEip8430 {
                nonce_sequence: sequence,
                calls: vec![vec![getter(target)]].try_into().unwrap(),
                ..base.clone()
            };
            let result = evm.transact_one(simulation_tx(body, payer, bytes!("79"))).unwrap();
            assert_eq!(
                result.output().unwrap().as_ref(),
                (if is_payer { payer } else { SENDER }).into_word().as_slice()
            );
        }
        let ordinary = |nonce| OpTransaction {
            base: TxEnv::builder()
                .caller(B)
                .nonce(nonce)
                .kind(revm::primitives::TxKind::Call(A))
                .data(Bytes::copy_from_slice(&selector))
                .gas_limit(100_000)
                .build()
                .unwrap(),
            enveloped_tx: Some(bytes!("02")),
            ..Default::default()
        };
        assert_eq!(
            evm.transact_one(ordinary(0)).unwrap().output().unwrap().as_ref(),
            B.into_word().as_slice()
        );
        let failed =
            TxEip8430 { nonce_sequence: 2, calls: vec![vec![call(C)]].try_into().unwrap(), ..base };
        assert!(!evm.transact_one(simulation_tx(failed, D, bytes!("79"))).unwrap().is_success());
        assert_eq!(
            evm.transact_one(ordinary(1)).unwrap().output().unwrap().as_ref(),
            B.into_word().as_slice()
        );
    }
}

#[cfg(feature = "optional_fee_charge")]
#[test]
fn fee_free_simulation_preserves_payer_and_vault_balances_but_executes_value() {
    use crate::constants::{BASE_FEE_RECIPIENT, L1_FEE_RECIPIENT, OPERATOR_FEE_RECIPIENT};
    use revm::{ExecuteEvm, inspector::NoOpInspector};
    let mut ctx = fixture(vec![vec![Call { value: U256::ONE, ..call(A) }]], &[]);
    ctx.cfg.disable_fee_charge = true;
    ctx.block.basefee = 2;
    ctx.block.beneficiary = C;
    ctx.chain.l2_block = Some(ctx.block.number);
    ctx.chain.tx_l1_cost = Some(U256::from(100));
    ctx.chain.operator_fee_constant = Some(U256::from(13));
    let body = TxEip8430 {
        max_fee_per_gas: 10,
        max_priority_fee_per_gas: 2,
        ..super::super::body(&ctx.tx).unwrap().clone()
    };
    let mut evm = crate::OpEvm::new_rpc_simulation(ctx, NoOpInspector {});
    assert!(evm.transact_one(simulation_tx(body, B, bytes!("79"))).unwrap().is_success());
    let state = evm.finalize();
    assert_eq!(state[&SENDER].info.balance, U256::from(9));
    assert_eq!(state[&A].info.balance, U256::ONE);
    for address in [B, C, BASE_FEE_RECIPIENT, L1_FEE_RECIPIENT, OPERATOR_FEE_RECIPIENT] {
        assert!(state.get(&address).is_none_or(|account| account.info.balance.is_zero()));
    }
}

#[test]
fn precompile_failure_in_a_phase_reverts_without_halt_context() {
    use revm::{ExecuteEvm, context_interface::result::ExecutionResult, inspector::InspectEvm};
    // (1, 1) is not on the BN254 curve, so ECADD halts with a non-OOG precompile error.
    let mut point = [0u8; 128];
    point[31] = 1;
    point[63] = 1;
    let ecadd = Call { data: Bytes::copy_from_slice(&point), ..call(Address::with_last_byte(6)) };
    let ctx = fixture(vec![vec![call(A)], vec![ecadd]], &[(A, bytes!("00"))]);
    let (run, trace) = both(ctx.clone(), None);
    assert_eq!((run.phases, run.result.result), (1, InstructionResult::Revert));
    // Phase calls run at journal depth 1, below revm's top-level precompile error context.
    assert_eq!(trace.0[1].2, 1);
    let mut results = Vec::new();
    for inspect in [false, true] {
        let mut evm = crate::OpEvm::new_rpc_simulation(ctx.clone(), CallTrace::default());
        let result = if inspect {
            evm.inspect_one_tx(ctx.tx.clone())
        } else {
            evm.transact_one(ctx.tx.clone())
        }
        .unwrap();
        assert!(matches!(result, ExecutionResult::Revert { .. }), "{result:?}");
        // No assertion on the precompile error context: the handler clears it at the end of
        // every transaction. The journal depth check above catches a return to depth 0.
        results.push(result);
    }
    assert_eq!(results[0], results[1]);
}

#[test]
fn custom_inspector_sees_one_root_around_all_phases() {
    use revm::{
        context_interface::result::ExecutionResult, inspector::InspectEvm, interpreter::CallValue,
    };

    #[derive(Default)]
    struct Events {
        enter: Vec<(CallInputs, usize)>,
        exit: Vec<(Address, InstructionResult, u64, usize)>,
    }
    impl Inspector<TestCtx> for Events {
        fn call(&mut self, ctx: &mut TestCtx, inputs: &mut CallInputs) -> Option<CallOutcome> {
            self.enter.push((inputs.clone(), ctx.journal().depth()));
            // Truncating the root must not skip the phases.
            (inputs.target_address == SENDER).then(|| CallOutcome::new_oog(0, 0..0, 0))
        }

        fn call_end(&mut self, ctx: &mut TestCtx, inputs: &CallInputs, out: &mut CallOutcome) {
            let gas = out.result.gas.total_gas_spent();
            self.exit.push((inputs.target_address, out.result.result, gas, ctx.journal().depth()));
        }
    }

    for (phases, expected) in [
        (vec![vec![call(A)], vec![call(B)]], InstructionResult::Return),
        (vec![vec![call(A)], vec![call(C)]], InstructionResult::Revert),
    ] {
        let ctx = fixture(phases, &[(A, bytes!("00")), (B, bytes!("00")), (C, bytes!("5f5ffd"))]);
        let limit = ctx.tx.base.gas_limit;
        let mut evm = crate::OpEvm::new_rpc_simulation(ctx.clone(), Events::default());
        let result = evm.inspect_one_tx(ctx.tx.clone()).unwrap();
        assert_eq!(result.is_success(), expected == InstructionResult::Return);
        assert!(!matches!(result, ExecutionResult::Halt { .. }));
        let events = &evm.0.inspector;
        let (root, depth) = &events.enter[0];
        assert_eq!(*depth, 0);
        assert_eq!(
            (root.caller, root.target_address, root.bytecode_address),
            (SENDER, SENDER, SENDER)
        );
        assert_eq!((root.scheme, root.value.clone()), (CallScheme::Call, CallValue::default()));
        assert_eq!(root.gas_limit, limit);
        // Both phase calls sit at journal depth 1 under the root.
        let phases: Vec<_> =
            events.enter[1..].iter().map(|(i, d)| (i.target_address, *d)).collect();
        assert_eq!(phases[0], (A, 1));
        assert_eq!(phases.len(), 2);
        assert!(phases.iter().all(|(_, d)| *d == 1));
        let last = events.exit.last().unwrap();
        assert_eq!(events.exit.len(), 3);
        assert_eq!(*last, (SENDER, expected, result.tx_gas_used(), 0));
    }
}
