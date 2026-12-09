//! Transaction-scoped call trees for the Geth and Parity call tracers.

use crate::OpTx;
use alloy_primitives::{Address, Bytes, Log, U256};
use op_revm::transaction::Eip8430TxParts;
use revm::{
    Inspector,
    context::{ContextTr, JournalTr},
    context_interface::result::ResultAndState,
    inspector::JournalExt,
    interpreter::{
        CallInputs, CallOutcome, CreateInputs, CreateOutcome, InstructionResult, Interpreter,
    },
};
use revm_inspectors::tracing::{
    CallTraceArena, TracingInspector,
    types::{CallTrace, TraceMemberOrder},
};

/// Collect one execution with the supplied inspector configuration and resource budget.
/// The callback runs the same transaction once through the caller's inspected EVM.
/// A failed execution drops the partial tree. For block replay the callback can return
/// the canonical post-exec result, including the block's SDM refund.
pub fn trace_transaction<H, E>(
    tx: OpTx,
    mut inspector: TracingInspector,
    execute: impl FnOnce(OpTx, &mut Eip8430CallTracer) -> Result<ResultAndState<H>, E>,
) -> Result<(ResultAndState<H>, TracingInspector), E> {
    inspector.fuse();
    let tree = tx.eip8430.as_deref().map(|parts| {
        let data = match parts {
            Eip8430TxParts::Signed(_) if inspector.config().record_inputs => {
                tx.enveloped_tx.clone().unwrap_or_default()
            }
            _ => Bytes::new(),
        };
        let mut tree = CallTraceArena::default();
        tree.nodes_mut()[0].trace = CallTrace {
            caller: tx.base.caller,
            address: tx.base.caller,
            data,
            // The handler validates this effective limit for signed and simulated inputs.
            gas_limit: tx.base.gas_limit,
            ..Default::default()
        };
        tree
    });
    let mut tracer = Eip8430CallTracer { inspector, tree };
    let result = execute(tx, &mut tracer)?;
    if let Some(mut tree) = tracer.tree {
        let root = &mut tree.nodes_mut()[0].trace;
        root.success = result.result.is_success();
        root.status =
            Some(if root.success { InstructionResult::Return } else { InstructionResult::Revert });
        root.output = result.result.output().cloned().unwrap_or_default();
        root.gas_used = result.result.tx_gas_used();
        root.gas_refund_counter = result.result.gas().final_refunded();
        *tracer.inspector.traces_mut() = tree;
    }
    Ok((result, tracer.inspector))
}

/// Inspector supplied by [`trace_transaction`] to the normal inspected execution path.
#[derive(Debug)]
pub struct Eip8430CallTracer {
    inspector: TracingInspector,
    tree: Option<CallTraceArena>,
}

impl Eip8430CallTracer {
    /// Move a completed top-level call into the transaction tree before the upstream
    /// inspector reuses node zero. Budget, log indices and step limits span all calls.
    fn append_call(tree: &mut CallTraceArena, inspector: &mut TracingInspector, exclude: bool) {
        let dest = tree.nodes_mut();
        let offset = dest.len();
        let root = &mut dest[0];
        if !exclude {
            root.ordering.push(TraceMemberOrder::Call(root.children.len()));
            root.children.push(offset);
        }
        let source = inspector.traces_mut().nodes_mut();
        for mut node in source.drain(..) {
            if node.parent.is_none() && exclude {
                node.trace.maybe_precompile = Some(true);
            }
            node.idx += offset;
            node.parent = Some(node.parent.map_or(0, |parent| parent + offset));
            for child in &mut node.children {
                *child += offset;
            }
            node.trace.depth += 1;
            dest.push(node);
        }
        source.push(Default::default());
    }
}

impl<CTX: ContextTr<Journal: JournalExt>> Inspector<CTX> for Eip8430CallTracer {
    fn initialize_interp(&mut self, interp: &mut Interpreter, ctx: &mut CTX) {
        self.inspector.initialize_interp(interp, ctx);
    }

    fn step(&mut self, interp: &mut Interpreter, ctx: &mut CTX) {
        self.inspector.step(interp, ctx);
    }

    fn step_end(&mut self, interp: &mut Interpreter, ctx: &mut CTX) {
        self.inspector.step_end(interp, ctx);
    }

    fn log(&mut self, ctx: &mut CTX, log: Log) {
        self.inspector.log(ctx, log);
    }

    fn call(&mut self, ctx: &mut CTX, inputs: &mut CallInputs) -> Option<CallOutcome> {
        self.inspector.call(ctx, inputs)
    }

    fn call_end(&mut self, ctx: &mut CTX, inputs: &CallInputs, outcome: &mut CallOutcome) {
        self.inspector.call_end(ctx, inputs, outcome);
        if let Some(tree) = self.tree.as_mut().filter(|_| ctx.journal().depth() == 0) {
            let exclude = self.inspector.config().exclude_precompile_calls
                && inputs.call_value().is_zero()
                && ctx.journal().precompile_addresses().contains(&inputs.bytecode_address);
            Self::append_call(tree, &mut self.inspector, exclude);
        }
    }

    fn create(&mut self, ctx: &mut CTX, inputs: &mut CreateInputs) -> Option<CreateOutcome> {
        self.inspector.create(ctx, inputs)
    }

    fn create_end(&mut self, ctx: &mut CTX, inputs: &CreateInputs, outcome: &mut CreateOutcome) {
        self.inspector.create_end(ctx, inputs, outcome);
    }

    fn selfdestruct(&mut self, contract: Address, target: Address, value: U256) {
        <TracingInspector as Inspector<CTX>>::selfdestruct(
            &mut self.inspector,
            contract,
            target,
            value,
        );
    }
}
