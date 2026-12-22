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

#[cfg(test)]
mod tests {
    extern crate std;

    use super::*;
    use alloc::{sync::Arc, vec};
    use alloy_consensus::Sealable;
    use alloy_eips::{Decodable2718, Encodable2718};
    use alloy_primitives::Bytes;
    use evm2::block::{BlockExecutionError, BlockValidationError};
    use kona_executor::{
        ExecutorError, MAX_RLP_BLOCK_SIZE, NoopTrieDBProvider, TrieDBError,
        test_utils::{DiskTrieNodeProvider, TestTrieNodeProviderError, load_test_fixture},
    };
    use kona_mpt::{NoopTrieHinter, TrieNode, TrieProvider};
    use op_alloy_consensus::OpTxEnvelope;
    use std::path::PathBuf;

    type NoopKonaExecutor<'a> = KonaExecutor<'a, NoopTrieDBProvider, NoopTrieHinter>;

    /// The driver only falls back to a deposit-only block when the production executor says the
    /// payload itself is invalid. Node-local failures (missing witnesses, executor lifecycle,
    /// database errors surfacing through evm2) must propagate instead, or a host that withholds
    /// a preimage could force a deposit-only block. The driver's own tests use a stand-in
    /// executor, so this pins the classification of the executor kona actually runs.
    #[test]
    fn kona_executor_classifies_like_executor_error() {
        let cases = [
            (
                "trie provider",
                ExecutorError::TrieDBError(TrieDBError::Provider("missing witness".into())),
                false,
            ),
            ("missing executor", ExecutorError::MissingExecutor, false),
            (
                "database validation",
                ExecutorError::ExecutionError(BlockExecutionError::Validation(
                    BlockValidationError::IncrementBalanceFailed,
                )),
                false,
            ),
            (
                "internal execution",
                ExecutorError::ExecutionError(BlockExecutionError::msg("database failure")),
                false,
            ),
            ("block gas", ExecutorError::BlockGasLimitExceeded, true),
            (
                "transaction gas",
                ExecutorError::ExecutionError(BlockExecutionError::Validation(
                    BlockValidationError::TransactionGasLimitMoreThanAvailableBlockGas {
                        transaction_gas_limit: 2,
                        block_available_gas: 1,
                    },
                )),
                true,
            ),
        ];

        for (name, error, expected) in cases {
            assert_eq!(
                <NoopKonaExecutor<'_> as Executor>::is_invalid_payload_error(&error),
                expected,
                "{name}"
            );
            assert_eq!(error.is_invalid_payload(), expected, "{name}: ExecutorError disagrees");
        }
    }

    /// [`DiskTrieNodeProvider`] owns a `RocksDB` handle and is not `Clone`, which
    /// [`KonaExecutor`] requires of its provider.
    #[derive(Debug, Clone)]
    struct SharedDiskProvider(Arc<DiskTrieNodeProvider>);

    impl TrieProvider for SharedDiskProvider {
        type Error = TestTrieNodeProviderError;

        fn trie_node_by_hash(&self, key: B256) -> Result<TrieNode, Self::Error> {
            self.0.trie_node_by_hash(key)
        }
    }

    impl TrieDBProvider for SharedDiskProvider {
        fn bytecode_by_hash(&self, code_hash: B256) -> Result<Bytes, Self::Error> {
            self.0.bytecode_by_hash(code_hash)
        }

        fn header_by_hash(&self, hash: B256) -> Result<Header, Self::Error> {
            self.0.header_by_hash(hash)
        }
    }

    /// `update_safe_head` must replace the stateless builder, not keep an existing one: the
    /// driver calls it before every block and again before a deposit-only retry, and a stale
    /// builder would execute on the wrong parent state.
    #[tokio::test]
    async fn update_safe_head_replaces_the_builder() {
        let fixture_path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("../executor/testdata/block-2510901.tar.gz");
        let loaded = load_test_fixture(fixture_path).await;
        let fixture = loaded.fixture;
        assert!(
            fixture
                .rollup_config
                .is_mantle_arsia_active(fixture.executing_payload.payload_attributes.timestamp),
            "fixture must be post-Arsia: op-evm2 executes from Arsia only"
        );

        let mut executor = KonaExecutor::new(
            &fixture.rollup_config,
            SharedDiskProvider(Arc::new(loaded.provider)),
            NoopTrieHinter,
            op_evm2::op_precompiles as DefaultOpPrecompiles,
            None,
        );

        // A builder on a bogus parent first, then the real parent.
        executor.update_safe_head(Header::default().seal_slow());
        executor.update_safe_head(fixture.parent_header.clone().seal_slow());

        let outcome = executor
            .execute_payload(fixture.executing_payload)
            .await
            .expect("execution on the real parent succeeds");
        assert_eq!(outcome.header.hash(), fixture.expected_block_hash);
    }

    /// `[MANTLE]` The driver's sequence for a block above EIP-7934's size limit, on the production
    /// executor: the block is rejected as an invalid payload, the safe head is reset, and the
    /// deposits-only block builds. The rejection comes after the block's changes are applied to the
    /// trie, so the deposits-only block must equal the one a fresh executor builds.
    #[tokio::test]
    async fn oversized_block_is_replaced_with_its_deposits() {
        let fixture_path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("../executor/testdata/block-2300046.tar.gz");
        let loaded = load_test_fixture(fixture_path).await;
        let fixture = loaded.fixture;
        let provider = SharedDiskProvider(Arc::new(loaded.provider));
        let parent = fixture.parent_header.clone().seal_slow();
        let new_executor = || {
            let mut executor = KonaExecutor::new(
                &fixture.rollup_config,
                provider.clone(),
                NoopTrieHinter,
                op_evm2::op_precompiles as DefaultOpPrecompiles,
                None,
            );
            executor.update_safe_head(parent.clone());
            executor
        };

        let l1_info = fixture.executing_payload.transactions.as_ref().unwrap()[0].clone();
        let mut deposits_only = fixture.executing_payload.clone();
        deposits_only.transactions = Some(vec![l1_info.clone()]);
        // What makes the block oversized stands for the batch's transactions, which the driver
        // strips. It is a deposit here, failing for its gas limit, as that needs no funded sender.
        let OpTxEnvelope::Deposit(deposit) = OpTxEnvelope::decode_2718_exact(&l1_info).unwrap()
        else {
            panic!("the first transaction is the L1 info deposit")
        };
        let mut large = deposit.into_inner();
        large.input = vec![0u8; MAX_RLP_BLOCK_SIZE].into();
        large.gas_limit = 21_000;
        let mut oversized = fixture.executing_payload.clone();
        oversized
            .transactions
            .as_mut()
            .unwrap()
            .push(OpTxEnvelope::Deposit(large.seal_slow()).encoded_2718().into());

        let mut executor = new_executor();
        let err = executor.execute_payload(oversized).await.unwrap_err();
        assert!(matches!(err, ExecutorError::BlockTooLarge { .. }), "{err}");
        assert!(<NoopKonaExecutor<'_> as Executor>::is_invalid_payload_error(&err));

        executor.update_safe_head(parent.clone());
        let retried = executor.execute_payload(deposits_only.clone()).await.unwrap();
        let mut fresh = new_executor();
        let expected = fresh.execute_payload(deposits_only).await.unwrap();
        assert_eq!(retried.header, expected.header);
        assert_eq!(executor.compute_output_root().unwrap(), fresh.compute_output_root().unwrap());
    }
}
