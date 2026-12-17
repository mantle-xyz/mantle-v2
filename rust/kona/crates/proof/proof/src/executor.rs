//! An executor constructor.

use alloc::boxed::Box;
use alloy_consensus::{Header, Sealed};
use alloy_primitives::B256;
use async_trait::async_trait;
use core::fmt::Debug;
use kona_driver::Executor;
// [MANTLE] The stateless builder executes on op-evm2: the only part a caller plugs in is the
// precompiles, which a zkVM program replaces with accelerated ones. op-evm2 builds Mantle's
// receipts itself, so there is no EVM factory or receipt builder to pass.
use kona_executor::{
    BlockBuildingOutcome, DefaultOpPrecompiles, OpPrecompilesFactory, StatelessL2Builder,
    TrieDBProvider,
};
use kona_genesis::RollupConfig;
use kona_mpt::TrieHinter;
use op_alloy_consensus::OpReceipt;
use op_alloy_rpc_types_engine::OpPayloadAttributes;

/// An executor wrapper type.
///
/// `F` selects the precompiles of the EVM, see [`OpPrecompilesFactory`]; the default is
/// op-evm2's.
#[derive(Debug)]
pub struct KonaExecutor<'a, P, H, F = DefaultOpPrecompiles>
where
    P: TrieDBProvider + Send + Sync + Clone,
    H: TrieHinter + Send + Sync + Clone,
{
    /// The rollup config for the executor.
    rollup_config: &'a RollupConfig,
    /// The trie provider for the executor.
    trie_provider: P,
    /// The trie hinter for the executor.
    trie_hinter: H,
    /// The precompiles. Cloned into each stateless builder spun up at `update_safe_head`.
    precompiles: F,
    /// The executor.
    inner: Option<StatelessL2Builder<'a, P, H, F>>,
}

impl<'a, P, H, F> KonaExecutor<'a, P, H, F>
where
    P: TrieDBProvider + Send + Sync + Clone,
    H: TrieHinter + Send + Sync + Clone,
{
    /// Creates a new executor.
    pub const fn new(
        rollup_config: &'a RollupConfig,
        trie_provider: P,
        trie_hinter: H,
        precompiles: F,
        inner: Option<StatelessL2Builder<'a, P, H, F>>,
    ) -> Self {
        Self { rollup_config, trie_provider, trie_hinter, precompiles, inner }
    }
}

#[async_trait]
impl<P, H, F> Executor for KonaExecutor<'_, P, H, F>
where
    P: TrieDBProvider + Debug + Send + Sync + Clone,
    H: TrieHinter + Debug + Send + Sync + Clone,
    F: OpPrecompilesFactory + Clone + Send + Sync,
{
    type Error = kona_executor::ExecutorError;
    type Receipt = OpReceipt;

    /// Waits for the executor to be ready.
    async fn wait_until_ready(&mut self) {
        /* no-op for the kona executor */
        /* This is used when an engine api is used instead of a stateless block executor */
    }

    /// Updates the safe header.
    ///
    /// Since the L2 block executor is stateless, on an update to the safe head,
    /// a new executor is created with the updated header.
    fn update_safe_head(&mut self, header: Sealed<Header>) {
        self.inner = Some(StatelessL2Builder::with_precompiles(
            self.rollup_config,
            self.precompiles.clone(),
            self.trie_provider.clone(),
            self.trie_hinter.clone(),
            header,
        ));
    }

    /// Execute the given payload attributes.
    async fn execute_payload(
        &mut self,
        attributes: OpPayloadAttributes,
    ) -> Result<BlockBuildingOutcome<OpReceipt>, Self::Error> {
        self.inner.as_mut().map_or_else(
            || Err(kona_executor::ExecutorError::MissingExecutor),
            |e| e.build_block(attributes),
        )
    }

    fn is_invalid_payload_error(error: &Self::Error) -> bool {
        error.is_invalid_payload()
    }

    /// Computes the output root.
    fn compute_output_root(&mut self) -> Result<B256, Self::Error> {
        self.inner.as_mut().map_or_else(
            || Err(kona_executor::ExecutorError::MissingExecutor),
            |e| e.compute_output_root(),
        )
    }
}
