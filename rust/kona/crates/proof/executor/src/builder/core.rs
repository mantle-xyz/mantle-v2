//! Stateless OP Stack L2 block builder implementation.
//!
//! The [`StatelessL2Builder`] provides a complete block building and execution engine
//! for OP Stack L2 chains that operates in a stateless manner, pulling required state
//! data from a [`TrieDB`] during execution rather than maintaining full state.

use super::assemble::validate_block_size;
use crate::{ExecutorError, ExecutorResult, TrieDB, TrieDBError, TrieDBProvider};
use alloc::{string::ToString, vec::Vec};
use alloy_consensus::{Header, Sealed, crypto::RecoveryError, transaction::Recovered};
use alloy_op_hardforks::OpHardforks;
use core::fmt::Debug;
// [MANTLE] Block execution on evm2 through op-evm2, the executor mantle-xyz/reth runs, in place of
// revm through op-revm and alloy-op-evm. op-evm2 carries Mantle's rules itself, so there is no
// EVM factory or receipt builder to plug in: only the precompiles, which a zkVM program replaces
// with accelerated ones.
use evm2::{
    block::{BlockExecutionResult, BlockExecutor},
    evm::{Db, precompile::PrecompileProvider},
};
use kona_genesis::RollupConfig;
use kona_mpt::TrieHinter;
use op_alloy_consensus::{
    OpReceipt, parse_post_exec_payload_from_transactions, validate_post_exec_entry_count,
};
use op_alloy_rpc_types_engine::OpPayloadAttributes;
use op_evm2::{
    OpBlockExecutionCtx, OpBlockExecutor, OpEvmTypes, OpSpecId, OpTx, PostExecMode, op_precompiles,
};

/// The precompiles of each [`OpSpecId`] that the [`StatelessL2Builder`] installs in its EVM.
///
/// Implemented for any `Fn(OpSpecId) -> P` where `P` is an evm2 [`PrecompileProvider`]: the
/// default is [`op_evm2::op_precompiles`]; a zkVM program passes precompiles that it accelerates.
///
/// An implementation is part of consensus. It must:
/// - return, for every spec, exactly the precompiles and gas costs of `op_precompiles(spec)`, with
///   the same input limits: only how they compute may differ;
/// - report a failure to obtain a result, such as a preimage the host does not serve, as
///   `PrecompileError::Fatal`. A `Halt` or `Revert` is an ordinary failed call that the block
///   commits, so a host that withholds a preimage would steer the proven state.
pub trait OpPrecompilesFactory {
    /// The precompiles of a spec.
    type Precompiles: PrecompileProvider<OpEvmTypes>;

    /// Returns the precompiles of `spec`.
    fn precompiles(&self, spec: OpSpecId) -> Self::Precompiles;
}

impl<F, P> OpPrecompilesFactory for F
where
    F: Fn(OpSpecId) -> P,
    P: PrecompileProvider<OpEvmTypes>,
{
    type Precompiles = P;

    fn precompiles(&self, spec: OpSpecId) -> P {
        self(spec)
    }
}

/// The default precompiles of the [`StatelessL2Builder`]: op-evm2's, unaccelerated.
pub type DefaultOpPrecompiles = fn(OpSpecId) -> evm2::Precompiles<OpEvmTypes>;

/// Stateless OP Stack L2 block builder that derives state from trie proofs during execution.
///
/// The [`StatelessL2Builder`] is a specialized block execution engine designed for fault proof
/// systems and stateless verification. Instead of maintaining full L2 state, it dynamically
/// retrieves required state data from a [`TrieDB`] backed by Merkle proofs and witnesses.
///
/// # Architecture
///
/// The builder operates in a stateless manner by:
/// 1. **Trie Database**: Uses [`TrieDB`] to access state via Merkle proofs
/// 2. **EVM Factory**: Creates execution environments with proof-backed state
/// 3. **Block Executor**: Executes transactions using witness-provided state
/// 4. **Receipt Generation**: Produces execution receipts and state commitments
///
/// # Stateless Execution Model
///
/// Traditional execution engines maintain full state databases, but the stateless model:
/// - Receives state witnesses containing only required data
/// - Verifies state access against Merkle proofs
/// - Executes transactions without persistent state storage
/// - Produces verifiable execution results and state commitments
///
/// # Use Cases
///
/// ## Fault Proof Systems
/// - Enables dispute resolution without full state replication
/// - Provides verifiable execution results for challenge games
/// - Supports optimistic rollup fraud proof generation
///
/// ## Stateless Verification
/// - Allows third parties to verify L2 blocks without full state
/// - Enables light clients to validate L2 execution
/// - Supports decentralized verification networks
///
/// # Performance Characteristics
///
/// - **Memory**: Lower memory usage than stateful execution (no full state)
/// - **I/O**: Higher I/O for proof verification and witness access
/// - **CPU**: Additional overhead for cryptographic proof verification
/// - **Determinism**: Guaranteed deterministic execution results
///
/// # Type Parameters
///
/// * `P` - Trie database provider implementing [`TrieDBProvider`]
/// * `H` - Trie hinter implementing [`TrieHinter`] for state access optimization
/// * `F` - The precompiles to install, see [`OpPrecompilesFactory`]
#[derive(Debug)]
pub struct StatelessL2Builder<'a, P, H, F = DefaultOpPrecompiles>
where
    P: TrieDBProvider,
    H: TrieHinter,
{
    /// The rollup configuration containing chain parameters and activation heights.
    pub(crate) config: &'a RollupConfig,
    /// The trie database providing stateless access to L2 state via Merkle proofs.
    pub(crate) trie_db: TrieDB<P, H>,
    /// The precompiles of each spec.
    pub(crate) precompiles: F,
    /// Test-only override for SDM activation while the fork is not yet scheduled.
    #[cfg(any(test, feature = "test-utils"))]
    pub(crate) sdm_active_override: Option<bool>,
}

impl<'a, P, H> StatelessL2Builder<'a, P, H>
where
    P: TrieDBProvider + Debug,
    H: TrieHinter + Debug,
{
    /// Creates a new stateless L2 block builder with op-evm2's precompiles.
    ///
    /// # Arguments
    /// * `config` - Rollup configuration with chain parameters and activation heights
    /// * `provider` - Trie database provider for state access
    /// * `hinter` - Trie hinter for optimizing state access patterns
    /// * `parent_header` - Sealed header of the parent block to build upon
    pub fn new(
        config: &'a RollupConfig,
        provider: P,
        hinter: H,
        parent_header: Sealed<Header>,
    ) -> Self {
        Self::with_precompiles(config, op_precompiles, provider, hinter, parent_header)
    }
}

impl<'a, P, H, F> StatelessL2Builder<'a, P, H, F>
where
    P: TrieDBProvider + Debug,
    H: TrieHinter + Debug,
    F: OpPrecompilesFactory,
{
    /// Creates a new stateless L2 block builder that installs the precompiles of `precompiles`.
    pub fn with_precompiles(
        config: &'a RollupConfig,
        precompiles: F,
        provider: P,
        hinter: H,
        parent_header: Sealed<Header>,
    ) -> Self {
        let trie_db = TrieDB::new(parent_header, provider, hinter);
        Self {
            config,
            trie_db,
            precompiles,
            #[cfg(any(test, feature = "test-utils"))]
            sdm_active_override: None,
        }
    }

    /// Overrides SDM activation for tests and fixture tooling.
    #[cfg(any(test, feature = "test-utils"))]
    pub const fn set_sdm_active_override(&mut self, sdm_active_override: Option<bool>) {
        self.sdm_active_override = sdm_active_override;
    }

    /// Returns whether SDM is active at the given timestamp.
    fn is_sdm_active(&self, timestamp: u64) -> bool {
        #[cfg(any(test, feature = "test-utils"))]
        if let Some(active) = self.sdm_active_override {
            return active;
        }

        self.config.is_sdm_active(timestamp)
    }

    /// Builds and executes a new L2 block using the provided payload attributes.
    ///
    /// This method performs the complete block building and execution process in a stateless
    /// manner, dynamically retrieving required state data via the trie database and producing
    /// a fully executed block with receipts and state commitments.
    ///
    /// # Arguments
    /// * `attrs` - Payload attributes containing transactions and block metadata
    ///
    /// # Returns
    /// * `Ok(BlockBuildingOutcome)` - Successfully built and executed block with receipts
    /// * `Err(ExecutorError)` - Block building or execution failure
    ///
    /// # Errors
    /// This method can fail due to various conditions:
    ///
    /// ## Input Validation Errors
    /// - [`ExecutorError::MissingGasLimit`]: Gas limit not provided in attributes
    /// - [`ExecutorError::MissingTransactions`]: Transaction list not provided
    /// - [`ExecutorError::MissingEIP1559Params`]: Required fee parameters missing (post-Holocene)
    /// - [`ExecutorError::MissingParentBeaconBlockRoot`]: Beacon root missing (post-Dencun)
    ///
    /// ## Execution Errors
    /// - [`ExecutorError::BlockGasLimitExceeded`]: Cumulative gas exceeds block limit
    /// - [`ExecutorError::UnsupportedTransactionType`]: Unknown transaction type encountered
    /// - [`ExecutorError::ExecutionError`]: EVM-level execution failures
    ///
    /// ## State Access Errors
    /// - [`ExecutorError::TrieDBError`]: State tree access or proof verification failures
    /// - Missing account data in witness
    /// - Invalid Merkle proofs
    ///
    /// ## Data Integrity Errors
    /// - [`ExecutorError::Recovery`]: Transaction signature recovery failures
    /// - [`ExecutorError::RLPError`]: Data encoding/decoding errors
    ///
    /// # Block Building Process
    ///
    /// The block building process follows these steps:
    ///
    /// 1. **Environment Setup**: Configure EVM environment with proper gas settings
    /// 2. **Witness Hinting**: Send payload witness hints to optimize state access
    /// 3. **Transaction Execution**: Execute each transaction in order with state updates
    /// 4. **Receipt Generation**: Generate execution receipts for all transactions
    /// 5. **State Commitment**: Compute final state roots and output commitments
    /// 6. **Block Assembly**: Assemble complete block with header and execution results
    ///
    /// # Stateless Execution Details
    ///
    /// Unlike traditional execution engines, this builder:
    /// - Resolves state access via Merkle proofs instead of database lookups
    /// - Validates all state access against cryptographic witnesses
    /// - Produces deterministic results independent of execution environment
    /// - Enables verification without full state replication
    ///
    /// # Performance Considerations
    ///
    /// - State access latency depends on proof verification overhead
    /// - Memory usage scales with witness size rather than full state
    /// - CPU overhead from cryptographic proof verification
    /// - I/O patterns optimized through trie hinter guidance
    pub fn build_block(
        &mut self,
        attrs: OpPayloadAttributes,
    ) -> ExecutorResult<BlockBuildingOutcome<OpReceipt>> {
        // Step 1. Set up the execution environment.
        let (base_fee_params, min_base_fee) = Self::active_base_fee_params(
            self.config,
            self.trie_db.parent_block_header(),
            attrs.payload_attributes.timestamp,
        )?;
        let evm_env = self.evm_env(
            self.trie_db.parent_block_header(),
            &attrs,
            &base_fee_params,
            min_base_fee,
        )?;
        let block_env = evm_env.block;
        // [MANTLE] Log the spec that `evm_env` resolved (op-evm2's
        // `spec_by_timestamp_after_bedrock`) instead of recomputing it — one source of truth.
        let resolved_spec = evm_env.spec();
        let parent_hash = self.trie_db.parent_block_header().seal();
        // Computed here, before `self.trie_db` is borrowed mutably below.
        let no_user_tx_activation_block = self.config.is_no_user_tx_activation_block(
            self.trie_db.parent_block_header().timestamp,
            attrs.payload_attributes.timestamp,
        );

        // Attempt to send a payload witness hint to the host. This hint instructs the host to
        // populate its preimage store with the preimages required to statelessly execute
        // this payload. This feature is experimental, so if the hint fails, we continue
        // without it and fall back on on-demand preimage fetching for execution.
        self.trie_db
            .hinter
            .hint_execution_witness(parent_hash, &attrs)
            .map_err(|e| TrieDBError::Provider(e.to_string()))?;

        info!(
            target: "block_builder",
            block_number = %block_env.number,
            block_timestamp = %block_env.timestamp,
            block_gas_limit = %block_env.gas_limit,
            spec_id = ?resolved_spec,
            transactions = attrs.transactions.as_ref().map_or(0, |txs| txs.len()),
            "Beginning block building."
        );

        // Compute SDM activation before borrowing `self.trie_db` mutably below.
        let sdm_active = self.is_sdm_active(block_env.timestamp.saturating_to());

        // Step 2. Decode and validate the block transactions within the payload attributes.
        validate_post_exec_entry_count(attrs.transactions.as_deref().unwrap_or_default())
            .map_err(|err| ExecutorError::InvalidPostExecPayload(err.to_string()))?;
        let transactions = attrs
            .recovered_transactions_with_encoded()
            .collect::<Result<Vec<_>, RecoveryError>>()
            .map_err(ExecutorError::Recovery)?;
        let post_exec_mode = parse_post_exec_payload_from_transactions(
            transactions.iter().map(|tx| tx.value().inner()),
            block_env.number.saturating_to(),
            sdm_active,
        )
        .map_err(|err| ExecutorError::InvalidPostExecPayload(err.into_string()))?
        .map(|parsed| PostExecMode::Verify(parsed.payload))
        .unwrap_or_default();

        let ctx = OpBlockExecutionCtx {
            parent_hash,
            no_user_tx_activation_block,
            parent_beacon_block_root: attrs.payload_attributes.parent_beacon_block_root,
            // This field is unused for individual block building jobs.
            extra_data: Default::default(),
            post_exec_mode,
        };

        // Step 3. Create the executor on the trie database, and execute the block. op-evm2's
        // executor tracks the block's state transitions itself and returns them on `finish`.
        let precompiles = &self.precompiles;
        let evm =
            evm_env.into_evm(Db::new(&mut self.trie_db), |spec| precompiles.precompiles(spec));
        let mut executor = OpBlockExecutor::new(evm, ctx, self.config);
        executor.apply_pre_execution_changes()?;
        for tx in &transactions {
            let encoded = tx.encoded_bytes().clone();
            let recovered = tx.value();
            // The L1 data fee is charged on the transaction's encoding, which `OpTx` carries.
            let evm_tx = Recovered::new_unchecked(
                OpTx::from_encoded(recovered.inner().clone(), encoded),
                recovered.signer(),
            );
            executor.execute_transaction((evm_tx, recovered.inner()))?;
        }
        let output = executor.finish()?;
        let ex_result = output.result;

        info!(
            target: "block_builder",
            gas_used = ex_result.gas_used,
            gas_limit = %block_env.gas_limit,
            "Finished block building. Beginning sealing job."
        );

        // Step 4. Seal the block, applying the block's changeset to the trie.
        let header = self.seal_block(&attrs, parent_hash, &block_env, &ex_result, output.state)?;

        // [MANTLE] EIP-7934, which Mantle enforces from Limb. Sealing has applied the changeset to
        // the trie: on this error, as on any other, the builder must not be reused, and the driver
        // resets it with `update_safe_head` before it retries with the deposits only.
        validate_block_size(
            self.config,
            &header,
            attrs.transactions.as_deref().unwrap_or_default(),
        )?;

        info!(
            target: "block_builder",
            number = header.number,
            hash = ?header.seal(),
            state_root = ?header.state_root,
            transactions_root = ?header.transactions_root,
            receipts_root = ?header.receipts_root,
            "Sealed new block",
        );

        // Update the parent block hash in the state database, preparing for the next block.
        self.trie_db.set_parent_block_header(header.clone());
        Ok((header, ex_result).into())
    }
}

/// The outcome of a block building operation, returning the sealed block [`Header`] and the
/// [`BlockExecutionResult`].
///
/// Generic over the receipt envelope so non-OP receipt shapes (e.g. CIP-64) can be carried out of
/// the builder.
#[derive(Debug, Clone)]
pub struct BlockBuildingOutcome<Receipt> {
    /// The block header.
    pub header: Sealed<Header>,
    /// The block execution result.
    pub execution_result: BlockExecutionResult<Receipt>,
}

impl<Receipt> From<(Sealed<Header>, BlockExecutionResult<Receipt>)>
    for BlockBuildingOutcome<Receipt>
{
    fn from((header, execution_result): (Sealed<Header>, BlockExecutionResult<Receipt>)) -> Self {
        Self { header, execution_result }
    }
}

#[cfg(test)]
mod tests;
