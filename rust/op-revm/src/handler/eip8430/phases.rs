//! Root CALL dispatch and phase-level rollback for EIP-8430.
use super::Eip8430TxParts;
use crate::{api::exec::OpContextTr, transaction::OpTxTr};
use op_alloy_consensus::transaction::eip8430::Call;
use revm::{
    bytecode::Bytecode,
    context::LocalContextTr,
    context_interface::{Cfg, ContextTr, Database, JournalTr, context::take_error},
    handler::{EvmTr, FrameResult, handler::EvmTrError},
    interpreter::{
        CallInput, CallInputs, CallOutcome, CallScheme, CallValue, FrameInput, Gas, GasTracker,
        InstructionResult, InterpreterResult, SharedMemory, interpreter_action::FrameInit,
    },
    primitives::{Address, Bytes},
};
use std::boxed::Box;

const fn access_cost(cold: bool) -> u64 {
    if cold { 2_600 } else { 100 }
}

/// Charges protocol dispatch before forwarding the remaining sender gas to a root frame.
/// A charge which does not fit fails this phase and leaves that charge unspent.
fn prepare_call<CTX: OpContextTr>(
    ctx: &mut CTX,
    sender: Address,
    call: &Call,
    first_call: bool,
    gas: &mut GasTracker,
) -> Result<Option<FrameInit>, <CTX::Db as Database>::Error> {
    let journal = ctx.journal_mut();
    let target = journal.load_account_with_code(call.to)?;
    let empty = target.data.is_empty();
    let mut access = if first_call { 0 } else { access_cost(target.is_cold) };
    let delegate = target.info.code.as_ref().and_then(Bytecode::eip7702_address);
    let info = if let Some(delegate) = delegate {
        let delegated = journal.load_account_with_code(delegate)?;
        access += access_cost(delegated.is_cold);
        &delegated.data.info
    } else {
        &target.data.info
    };
    let known_bytecode = (info.code_hash(), info.code.clone().unwrap_or_default());
    if !gas.record_regular_cost(access) {
        return Ok(None);
    }
    if !call.value.is_zero() &&
        call.to != sender &&
        empty &&
        journal.load_account(sender)?.info.balance >= call.value &&
        !gas.record_regular_cost(25_000)
    {
        return Ok(None);
    }
    // There are no live frames here. Each root starts with empty memory while reusing
    // the allocation and respecting the same memory limit as an ordinary transaction.
    let buffer = ctx.local().shared_memory_buffer();
    buffer.borrow_mut().clear();
    let mut memory = SharedMemory::new_with_buffer(buffer.clone());
    memory.set_memory_limit(ctx.cfg().memory_limit());
    let frame_input = FrameInput::Call(Box::new(CallInputs {
        input: CallInput::Bytes(call.data.clone()),
        return_memory_offset: 0..0,
        gas_limit: gas.remaining(),
        reservoir: 0,
        bytecode_address: call.to,
        known_bytecode,
        target_address: call.to,
        caller: sender,
        value: CallValue::Transfer(call.value),
        scheme: CallScheme::Call,
        is_static: false,
        charged_new_account_state_gas: false,
    }));
    Ok(Some(FrameInit { depth: 0, memory, frame_input }))
}

pub(in crate::handler) fn execute<EVM, E>(
    evm: &mut EVM,
    gas: &mut GasTracker,
    mut run_frame: impl FnMut(&mut EVM, FrameInit) -> Result<FrameResult, E>,
) -> Result<Option<FrameResult>, E>
where
    EVM: EvmTr<Context: OpContextTr>,
    E: EvmTrError<EVM>,
{
    let input = evm
        .ctx_ref()
        .tx()
        .shared_eip8430_input()
        .ok_or_else(|| E::from_string("missing EIP-8430 input for phase execution".into()))?;
    let body = match input.as_ref() {
        Eip8430TxParts::Signed(tx) => tx.body(),
        Eip8430TxParts::Simulation { body, .. } => body,
    };
    let sender = evm
        .ctx_ref()
        .chain()
        .eip8430
        .as_ref()
        .ok_or_else(|| E::from_string("missing EIP-8430 authorization for phase execution".into()))?
        .sender;
    // Close the runtime checkpoint opened around delegation and nonce consumption.
    evm.ctx_mut().journal_mut().checkpoint_commit();
    let mut committed = 0;
    let mut refund = 0i64;
    let mut output = Bytes::new();
    let mut status = InstructionResult::Return;
    let mut first_call = true;
    for phase in body.calls.iter() {
        let journal = evm.ctx_mut().journal_mut();
        debug_assert_eq!(journal.depth(), 0);
        // Retain the journal position without keeping another call depth open.
        let savepoint = journal.checkpoint();
        journal.checkpoint_commit();
        let mut phase_refund = 0i64;
        for call in phase {
            let init = prepare_call(evm.ctx_mut(), sender, call, first_call, gas)?;
            first_call = false;
            let Some(init) = init else {
                output = Bytes::new();
                status = InstructionResult::Revert;
                break;
            };
            let frame = run_frame(evm, init)?;
            take_error::<E, _>(evm.ctx_mut().error())?;
            let mut result = frame.into_interpreter_result();
            if result.result.is_halt() {
                result.gas.spend_all();
            }
            if !gas.record_regular_cost(result.gas.total_gas_spent()) {
                return Err(E::from_string("EIP-8430 frame exceeded its forwarded gas".into()));
            }
            output = result.output;
            if !result.result.is_ok() {
                status = InstructionResult::Revert;
                break;
            }
            phase_refund = phase_refund.saturating_add(result.gas.refunded());
        }
        if status == InstructionResult::Revert {
            evm.ctx_mut().journal_mut().checkpoint_revert(savepoint);
            break;
        }
        refund = refund.saturating_add(phase_refund);
        committed += 1;
    }
    debug_assert_eq!(evm.ctx_ref().journal().depth(), 0);
    let state = evm
        .ctx_mut()
        .chain_mut()
        .eip8430
        .as_mut()
        .ok_or_else(|| E::from_string("missing EIP-8430 state after phase execution".into()))?;
    state.committed_phases = Some(committed);
    let mut aggregate = Gas::new(gas.limit());
    aggregate.set_remaining(gas.remaining());
    aggregate.set_refund(refund);
    Ok(Some(FrameResult::Call(CallOutcome::new(
        InterpreterResult { result: status, output, gas: aggregate },
        0..0,
    ))))
}

#[cfg(test)]
mod tests;
