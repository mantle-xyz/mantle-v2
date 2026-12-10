//! Synthetic inspector events around a complete native transaction.
use crate::{
    OpTransactionError,
    api::exec::OpContextTr,
    handler::{IsTxError, OpHandler},
};
use revm::{
    context_interface::{
        ContextTr, JournalTr, Transaction,
        result::{ExecutionResult, FromStringError},
    },
    handler::{EthFrame, Handler, handler::EvmTrError},
    inspector::{Inspector, InspectorEvmTr, InspectorHandler},
    interpreter::{
        CallInput, CallInputs, CallOutcome, CallScheme, CallValue, Gas, InstructionResult,
        InterpreterResult, interpreter::EthInterpreter,
    },
    primitives::{KECCAK_EMPTY, U256},
};

impl<EVM, ERROR> OpHandler<EVM, ERROR, EthFrame<EthInterpreter>>
where
    EVM: InspectorEvmTr<Context: OpContextTr, Frame = EthFrame<EthInterpreter>>,
    ERROR: EvmTrError<EVM> + From<OpTransactionError> + FromStringError + IsTxError,
{
    pub(in crate::handler) fn inspect_eip8430_transaction(
        &mut self,
        evm: &mut EVM,
    ) -> Result<ExecutionResult<crate::OpHaltReason>, ERROR> {
        let mut root = None;
        let result = (|| {
            let intrinsic = self.validate(evm)?;
            let mut gas = self.tx_gas(evm, &intrinsic);
            let Some(pre) = self.pre_execution(evm, &mut gas)? else {
                let mut frame = self.runtime_oog_result(evm, &intrinsic, &mut gas)?;
                let billed = self.post_execution(evm, &mut frame, intrinsic, 0)?;
                return self.execution_result(evm, frame, billed);
            };
            evm.ctx_mut().journal_mut().checkpoint_commit();
            root = Some(open_root(evm));
            let mut frame = super::phases::execute(evm, &mut gas, |evm, frame| {
                self.inspect_run_exec_loop(evm, frame)
            })?;
            let billed =
                self.post_execution(evm, &mut frame, intrinsic, pre.eip7702_refund as i64)?;
            self.execution_result(evm, frame, billed)
        })()
        .or_else(|error| self.catch_error(evm, error));
        if let Some(root) = root {
            close_root(evm, &root, result.as_ref().ok());
        }
        result
    }
}

fn open_root<EVM: InspectorEvmTr>(evm: &mut EVM) -> CallInputs {
    let sender = evm.ctx_ref().tx().caller();
    let limit = evm.ctx_ref().tx().gas_limit();
    let root = CallInputs {
        // Empty calldata keeps the transaction envelope out of selector counts.
        input: CallInput::Bytes(Default::default()),
        return_memory_offset: 0..0,
        gas_limit: limit,
        reservoir: 0,
        bytecode_address: sender,
        known_bytecode: (KECCAK_EMPTY, Default::default()),
        target_address: sender,
        caller: sender,
        value: CallValue::Transfer(U256::ZERO),
        scheme: CallScheme::Call,
        is_static: false,
        charged_new_account_state_gas: false,
    };
    let (ctx, inspector) = evm.ctx_inspector();
    // This notification cannot short-circuit a transaction or modify its frame inputs.
    let _ = inspector.call(ctx, &mut root.clone());
    root
}

fn close_root<EVM: InspectorEvmTr>(
    evm: &mut EVM,
    root: &CallInputs,
    executed: Option<&ExecutionResult<crate::OpHaltReason>>,
) {
    let mut root_gas = Gas::new(root.gas_limit);
    let mut status = InstructionResult::Revert;
    let mut output = Default::default();
    if let Some(executed) = executed {
        root_gas.set_spent(executed.tx_gas_used());
        root_gas.set_refund(executed.gas().final_refunded() as i64);
        output = executed.output().cloned().unwrap_or_default();
        if executed.is_success() {
            status = InstructionResult::Return;
        }
    }
    let mut outcome =
        CallOutcome::new(InterpreterResult { result: status, output, gas: root_gas }, 0..0);
    let (ctx, inspector) = evm.ctx_inspector();
    inspector.call_end(ctx, root, &mut outcome);
}
