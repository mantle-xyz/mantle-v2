//! Contains the `[OpEvm]` type and its implementation of the execution EVM traits.
use crate::{OpSpecId, precompiles::OpPrecompiles};
use revm::{
    Database, Inspector,
    context::{Cfg, ContextError, ContextSetters, Evm, FrameStack},
    context_interface::ContextTr,
    handler::{
        EthFrame, EvmTr, FrameInitOrResult, ItemOrResult, PrecompileProvider,
        evm::FrameTr,
        instructions::{EthInstructions, InstructionProvider},
    },
    inspector::{InspectorEvmTr, JournalExt},
    interpreter::{InterpreterResult, interpreter::EthInterpreter},
};

// [MANTLE] Keep RPC simulation separate from block execution.
/// Origin of execution inputs accepted by this EVM instance.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Eip8430ExecutionMode {
    /// Block execution, including import and replay.
    Consensus,
    /// An EVM created by an RPC request simulation factory.
    RpcSimulation,
    /// An unsigned request executed in an eth_simulateV1 block.
    RpcSimulateV1,
}

impl Eip8430ExecutionMode {
    /// Whether this EVM accepts request-based native transaction material.
    pub const fn is_rpc_simulation(self) -> bool {
        matches!(self, Self::RpcSimulation | Self::RpcSimulateV1)
    }
}

/// Optimism EVM extends the [`Evm`] type with Optimism specific types and logic.
#[derive(Debug, Clone)]
pub struct OpEvm<
    CTX,
    INSP,
    I = EthInstructions<EthInterpreter, CTX>,
    P = OpPrecompiles,
    F = EthFrame<EthInterpreter>,
>(
    /// Inner EVM type.
    pub Evm<CTX, INSP, I, P, F>,
    Eip8430ExecutionMode,
);

impl<CTX: ContextTr<Cfg: Cfg<Spec: Into<OpSpecId> + Clone>>, INSP>
    OpEvm<CTX, INSP, EthInstructions<EthInterpreter, CTX>, OpPrecompiles>
{
    /// Create a new Optimism EVM.
    pub fn new(ctx: CTX, inspector: INSP) -> Self {
        Self::new_for_mode(ctx, inspector, Eip8430ExecutionMode::Consensus)
    }

    // [MANTLE] Select simulation mode only from the RPC entry point.
    /// Creates an isolated EVM for the request-based RPC simulation factory.
    pub fn new_rpc_simulation(ctx: CTX, inspector: INSP) -> Self {
        Self::new_for_mode(ctx, inspector, Eip8430ExecutionMode::RpcSimulation)
    }

    /// Builds an EVM with the execution policy selected by the caller's trusted entry point.
    pub fn new_for_mode(ctx: CTX, inspector: INSP, mode: Eip8430ExecutionMode) -> Self {
        let spec: OpSpecId = ctx.cfg().spec().into();
        Self(
            Evm::new_with_inspector(
                ctx,
                inspector,
                EthInstructions::new_mainnet_with_spec(spec.into()),
                OpPrecompiles::new_with_spec(spec),
            ),
            mode,
        )
    }

    /// Consumes self and returns the inner context.
    pub fn into_context(self) -> CTX {
        self.0.ctx
    }
}

impl<CTX, INSP, I, P, F> OpEvm<CTX, INSP, I, P, F> {
    /// Mode selected at construction and retained when wrapping inspectors.
    pub const fn eip8430_execution_mode(&self) -> Eip8430ExecutionMode {
        self.1
    }

    // [MANTLE] Preserve the native execution mode when replacing EVM components.
    /// Changes the inner EVM representation while retaining its execution mode.
    pub fn map_inner<OINSP, OP>(
        self,
        f: impl FnOnce(Evm<CTX, INSP, I, P, F>) -> Evm<CTX, OINSP, I, OP, F>,
    ) -> OpEvm<CTX, OINSP, I, OP, F> {
        OpEvm(f(self.0), self.1)
    }
}

impl<CTX, INSP, I, P> OpEvm<CTX, INSP, I, P> {
    /// Consumed self and returns a new Evm type with given Inspector.
    pub fn with_inspector<OINSP>(self, inspector: OINSP) -> OpEvm<CTX, OINSP, I, P> {
        OpEvm(self.0.with_inspector(inspector), self.1)
    }

    /// Consumes self and returns a new Evm type with given Precompiles.
    pub fn with_precompiles<OP>(self, precompiles: OP) -> OpEvm<CTX, INSP, I, OP> {
        OpEvm(self.0.with_precompiles(precompiles), self.1)
    }

    /// Consumes self and returns the inner Inspector.
    pub fn into_inspector(self) -> INSP {
        self.0.into_inspector()
    }
}

/// UPSTREAM-MIRROR(delegate): revm-inspector@43.0.3 `revm_inspector::InspectorEvmTr`
///
/// Forwards inspector EVM access to the inner mainnet-shaped EVM.
impl<CTX, INSP, I, P> InspectorEvmTr for OpEvm<CTX, INSP, I, P>
where
    CTX: ContextTr<Journal: JournalExt> + ContextSetters,
    I: InstructionProvider<Context = CTX, InterpreterTypes = EthInterpreter>,
    P: PrecompileProvider<CTX, Output = InterpreterResult>,
    INSP: Inspector<CTX, I::InterpreterTypes>,
{
    type Inspector = INSP;

    #[inline]
    fn all_inspector(
        &self,
    ) -> (
        &Self::Context,
        &Self::Instructions,
        &Self::Precompiles,
        &FrameStack<Self::Frame>,
        &Self::Inspector,
    ) {
        self.0.all_inspector()
    }

    #[inline]
    fn all_mut_inspector(
        &mut self,
    ) -> (
        &mut Self::Context,
        &mut Self::Instructions,
        &mut Self::Precompiles,
        &mut FrameStack<Self::Frame>,
        &mut Self::Inspector,
    ) {
        self.0.all_mut_inspector()
    }
}

/// UPSTREAM-MIRROR(delegate): revm-handler@43.0.3 `revm_handler::EvmTr`
///
/// Forwards selected EVM operations to the inner EVM. Re-check newly defaulted methods and
/// upstream overrides that this wrapper would otherwise miss.
impl<CTX, INSP, I, P> EvmTr for OpEvm<CTX, INSP, I, P, EthFrame<EthInterpreter>>
where
    CTX: ContextTr,
    I: InstructionProvider<Context = CTX, InterpreterTypes = EthInterpreter>,
    P: PrecompileProvider<CTX, Output = InterpreterResult>,
{
    type Context = CTX;
    type Instructions = I;
    type Precompiles = P;
    type Frame = EthFrame<EthInterpreter>;

    #[inline]
    fn all(
        &self,
    ) -> (&Self::Context, &Self::Instructions, &Self::Precompiles, &FrameStack<Self::Frame>) {
        self.0.all()
    }

    #[inline]
    fn all_mut(
        &mut self,
    ) -> (
        &mut Self::Context,
        &mut Self::Instructions,
        &mut Self::Precompiles,
        &mut FrameStack<Self::Frame>,
    ) {
        self.0.all_mut()
    }

    fn frame_init(
        &mut self,
        frame_input: <Self::Frame as FrameTr>::FrameInit,
    ) -> Result<
        ItemOrResult<&mut Self::Frame, <Self::Frame as FrameTr>::FrameResult>,
        ContextError<<<Self::Context as ContextTr>::Db as Database>::Error>,
    > {
        self.0.frame_init(frame_input)
    }

    fn frame_run(
        &mut self,
    ) -> Result<
        FrameInitOrResult<Self::Frame>,
        ContextError<<<Self::Context as ContextTr>::Db as Database>::Error>,
    > {
        self.0.frame_run()
    }

    #[doc = " Returns the result of the frame to the caller. Frame is popped from the frame stack."]
    #[doc = " Consumes the frame result or returns it if there is more frames to run."]
    fn frame_return_result(
        &mut self,
        result: <Self::Frame as FrameTr>::FrameResult,
    ) -> Result<
        Option<<Self::Frame as FrameTr>::FrameResult>,
        ContextError<<<Self::Context as ContextTr>::Db as Database>::Error>,
    > {
        self.0.frame_return_result(result)
    }
}

#[cfg(test)]
mod native_eip8430_tests {
    use super::*;
    use crate::{DefaultOp, OpBuilder};
    use revm::Context;

    #[test]
    fn execution_mode_follows_the_instance_and_its_inspector() {
        let consensus = Context::op().build_op();
        assert_eq!(consensus.eip8430_execution_mode(), Eip8430ExecutionMode::Consensus);
        let inspected = Context::op().build_op_with_inspector(());
        assert_eq!(inspected.eip8430_execution_mode(), Eip8430ExecutionMode::Consensus);
        let simulated = OpEvm::new_rpc_simulation(Context::op(), ()).with_inspector(());
        assert_eq!(simulated.eip8430_execution_mode(), Eip8430ExecutionMode::RpcSimulation);
        assert_eq!(consensus.eip8430_execution_mode(), Eip8430ExecutionMode::Consensus);
    }
}
