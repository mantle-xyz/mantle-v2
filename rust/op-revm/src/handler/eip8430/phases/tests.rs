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
    Context::op()
        .with_db(db)
        .with_tx(tx)
        .modify_cfg_chained(|cfg| cfg.set_spec_and_mainnet_gas_params(OpSpecId::MANTLE_AA))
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
    assert_eq!(trace.0, vec![(SENDER, A, 0), (SENDER, B, 0), (SENDER, C, 0)]);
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
    assert_eq!(trace.0, vec![(SENDER, A, 0), (A, C, 1), (SENDER, B, 0)]);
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
    use revm::{
        ExecuteEvm,
        context_interface::result::EVMError,
        inspector::{InspectEvm, NoOpInspector},
    };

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
        let mut evm = crate::OpEvm::new_rpc_simulation(ctx.clone().with_db(db), NoOpInspector {});
        let result = if inspect {
            evm.inspect_one_tx(ctx.tx.clone())
        } else {
            evm.transact_one(ctx.tx.clone())
        };
        assert_eq!(result.unwrap_err(), EVMError::Database(ReadFault));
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
        assert!(trace.0.iter().all(|(from, _, depth)| *from == sender && *depth == 0));
    }
}
