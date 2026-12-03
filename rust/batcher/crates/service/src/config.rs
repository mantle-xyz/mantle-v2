//! Full batcher runtime configuration.

use std::{net::SocketAddr, time::Duration};

use batcher_core::{ThrottleConfig, ThrottleController, ThrottleStrategy};
use batcher_encoder::EncoderConfig;
use batcher_tx_manager::{SignerConfig, TxManagerConfig};
use url::Url;

/// Full batcher configuration combining RPC endpoints, identity, encoding
/// parameters, submission limits, and optional throttling.
///
/// The batcher posts to the batch inbox of the rollup config of the kona-node it follows, read at
/// startup through `optimism_rollupConfig`.
#[derive(Debug, Clone)]
pub struct BatcherConfig {
    /// L1 HTTP RPC endpoint.
    pub l1_rpc_url: Url,
    /// [MANTLE] The sequencer's execution client (reth), which must expose the `debug`
    /// namespace: unsafe L2 blocks with their raw transactions, and `miner_setMaxDASize` when the
    /// [`throttle`](Self::throttle) is on. Replaces Base's list of sequencer endpoints: Mantle
    /// runs a single sequencer.
    pub l2_eth_rpc_url: Url,
    /// [MANTLE] The sequencer's rollup node (kona-node): `optimism_rollupConfig` and
    /// `optimism_syncStatus`.
    pub rollup_rpc_url: Url,
    /// Optional L1 `WebSocket` endpoint for new-block subscriptions.
    ///
    /// When set, the batcher also takes new L1 heads from a subscription over this connection,
    /// alongside polling [`l1_rpc_url`](Self::l1_rpc_url). A connection or subscription that
    /// fails or outlasts [`network_timeout`](Self::network_timeout) leaves polling alone. When
    /// absent, polling is used exclusively.
    pub l1_ws_url: Option<Url>,
    /// Signer configuration for signing L1 transactions.
    ///
    /// Must be `Some` before the batcher is started; a `None` value will cause
    /// startup to fail with a clear error rather than proceeding without an L1 identity.
    pub signer: Option<SignerConfig>,
    /// Whether Prometheus metrics are enabled for this service.
    ///
    /// When enabled, the service starts the signer account balance monitor.
    pub metrics_enabled: bool,
    /// Polling interval.
    pub poll_interval: Duration,
    /// Timeout of the RPC calls to L1, the execution client and the rollup node.
    pub network_timeout: Duration,
    /// Encoder configuration.
    pub encoder_config: EncoderConfig,
    /// Maximum number of in-flight (unconfirmed) transactions.
    pub max_pending_transactions: usize,
    /// L1 confirmations a submission waits for.
    pub num_confirmations: u64,
    /// Time after which an unconfirmed submission is resubmitted with a higher fee. Twice this
    /// value also bounds the drain of in-flight submissions at shutdown.
    pub resubmission_timeout: Duration,
    /// Times the first publication of a submission is retried when an RPC rejects its nonce as
    /// too high, as it temporarily does for an ordered nonce.
    pub publish_max_retries: usize,
    /// Delay between those retries.
    pub publish_retry_delay: Duration,
    /// Minimum L1 priority fee per gas (in wei) of calldata transactions, used in place of the
    /// tip the L1 node suggests when that one is lower.
    pub min_tip_cap: u128,
    /// Minimum L1 base fee (in wei) the fee cap of calldata transactions is computed from, used
    /// in place of the base fee of the latest L1 block when that one is lower.
    pub min_basefee: u128,
    /// Lowest `max_priority_fee_per_gas` per blob (in wei) of blob transactions, which the
    /// first one starts at.
    pub max_priority_fee_per_gas_per_blob_lower_bound: u128,
    /// Highest `max_priority_fee_per_gas` per blob (in wei) of blob transactions.
    pub max_priority_fee_per_gas_per_blob_upper_bound: u128,
    /// Share, in percent, of the `max_priority_fee_per_gas` per blob of a landed blob
    /// transaction that the next blob transaction starts from.
    pub max_priority_fee_per_gas_per_blob_decay_percent: u8,
    /// DA throttle configuration, `None` to disable the throttle.
    pub throttle: Option<ThrottleConfig>,
    /// How the throttle intensity grows with the DA backlog, unused when
    /// [`throttle`](Self::throttle) is `None`.
    pub throttle_strategy: ThrottleStrategy,
    /// Number of recent L1 blocks to inspect for a confirmed batcher transaction.
    ///
    /// When [`wait_node_sync`](Self::wait_node_sync) is enabled, recent batcher
    /// account nonce activity selects the L1 synchronization target in this window.
    /// This never changes the L2 backfill cursor.
    ///
    /// Must be zero unless [`wait_node_sync`](Self::wait_node_sync) is enabled.
    /// Must be at most [`MAX_CHECK_RECENT_TXS_DEPTH`](crate::MAX_CHECK_RECENT_TXS_DEPTH)
    /// (128). A value of 0 disables the scan (default).
    pub check_recent_txs_depth: u64,
    /// Socket address for the admin JSON-RPC API.
    ///
    /// When set, the batcher exposes the `admin_*` RPC namespace on this address.
    /// When `None` (the default), the admin server is disabled.
    pub admin_addr: Option<SocketAddr>,
    /// If `true`, start in a stopped state and defer batch submission until
    /// `admin_startBatcher` is called via the admin API.
    pub stopped: bool,
    /// If `true`, block startup until the rollup node has processed the selected
    /// L1 synchronization target.
    ///
    /// Useful when the batcher is started before the node has finished its
    /// initial sync — without this gate the initial backfill would race the
    /// node's derivation pipeline and could submit redundant data.
    pub wait_node_sync: bool,
    /// Budget for retrying one-shot startup RPCs, and the maximum time to wait
    /// for the rollup node to report sync when [`wait_node_sync`](Self::wait_node_sync)
    /// is set.
    ///
    /// On expiry the service exits with an error rather than hanging
    /// indefinitely, giving operators a clear signal that the upstream node is
    /// misconfigured or unreachable. Default: 10 minutes.
    pub wait_node_sync_timeout: Duration,
    /// When `true` and DA-backlog throttling is active, force the encoder to
    /// emit blob-typed submissions even when its configured `da_type` is
    /// calldata. No-op for blob-configured batchers. Default: `true`.
    pub force_blobs_when_throttling: bool,
    /// [MANTLE] DA type `auto`: pick blobs or calldata per submission from L1 prices, like Go
    /// op-batcher's `--data-availability-type auto`. Requires
    /// [`EncoderConfig::max_calldata_frame_size`](batcher_encoder::EncoderConfig) so calldata
    /// frames stay within L1 transaction pool limits. Default: `false`.
    pub da_auto: bool,
}

impl Default for BatcherConfig {
    fn default() -> Self {
        Self {
            l1_rpc_url: "http://localhost:8545".parse().expect("valid default URL"),
            l1_ws_url: None,
            l2_eth_rpc_url: "http://localhost:9545".parse().expect("valid default URL"),
            rollup_rpc_url: "http://localhost:7545".parse().expect("valid default URL"),
            signer: None,
            metrics_enabled: false,
            poll_interval: Duration::from_secs(1),
            network_timeout: Duration::from_secs(10),
            encoder_config: EncoderConfig::default(),
            max_pending_transactions: 1,
            num_confirmations: 1,
            resubmission_timeout: Duration::from_secs(48),
            publish_max_retries: 10,
            publish_retry_delay: Duration::from_secs(1),
            min_tip_cap: 0,
            min_basefee: 0,
            max_priority_fee_per_gas_per_blob_lower_bound: 10_000_000,
            max_priority_fee_per_gas_per_blob_upper_bound: 10_000_000_000,
            max_priority_fee_per_gas_per_blob_decay_percent: 90,
            throttle: Some(ThrottleConfig::default()),
            throttle_strategy: ThrottleStrategy::Quadratic,
            check_recent_txs_depth: 0,
            admin_addr: None,
            stopped: false,
            wait_node_sync: false,
            wait_node_sync_timeout: Duration::from_secs(600),
            force_blobs_when_throttling: true,
            da_auto: false,
        }
    }
}

impl BatcherConfig {
    /// The transaction manager configuration: the settings the batcher exposes, its
    /// [`network_timeout`](Self::network_timeout), and the tx manager's defaults for the rest.
    pub fn tx_manager_config(&self) -> TxManagerConfig {
        TxManagerConfig {
            num_confirmations: self.num_confirmations,
            resubmission_timeout: self.resubmission_timeout,
            publish_max_retries: self.publish_max_retries,
            publish_retry_delay: self.publish_retry_delay,
            min_tip_cap: self.min_tip_cap,
            min_basefee: self.min_basefee,
            max_priority_fee_per_gas_per_blob_lower_bound: self
                .max_priority_fee_per_gas_per_blob_lower_bound,
            max_priority_fee_per_gas_per_blob_upper_bound: self
                .max_priority_fee_per_gas_per_blob_upper_bound,
            max_priority_fee_per_gas_per_blob_decay_percent: self
                .max_priority_fee_per_gas_per_blob_decay_percent,
            network_timeout: self.network_timeout,
            ..TxManagerConfig::default()
        }
    }

    /// The throttle controller the batcher starts with: the configured
    /// [`throttle_strategy`](Self::throttle_strategy) and [`throttle`](Self::throttle) config, or
    /// [`ThrottleController::disabled`] when `throttle` is `None`.
    pub fn throttle_controller(&self) -> ThrottleController {
        self.throttle.clone().map_or_else(ThrottleController::disabled, |config| {
            ThrottleController::new(config, self.throttle_strategy)
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The tx manager gets the settings the batcher exposes and the batcher's network timeout,
    /// and keeps its own defaults for the rest.
    #[test]
    fn tx_manager_config_carries_the_exposed_settings_and_the_network_timeout() {
        let config = BatcherConfig {
            num_confirmations: 3,
            resubmission_timeout: Duration::from_secs(30),
            publish_max_retries: 7,
            publish_retry_delay: Duration::from_secs(2),
            min_tip_cap: 10_000_000,
            min_basefee: 250_000_000,
            max_priority_fee_per_gas_per_blob_lower_bound: 20_000_000,
            max_priority_fee_per_gas_per_blob_upper_bound: 5_000_000_000,
            max_priority_fee_per_gas_per_blob_decay_percent: 50,
            network_timeout: Duration::from_secs(4),
            ..BatcherConfig::default()
        };

        assert_eq!(
            config.tx_manager_config(),
            TxManagerConfig {
                num_confirmations: 3,
                resubmission_timeout: Duration::from_secs(30),
                publish_max_retries: 7,
                publish_retry_delay: Duration::from_secs(2),
                min_tip_cap: 10_000_000,
                min_basefee: 250_000_000,
                max_priority_fee_per_gas_per_blob_lower_bound: 20_000_000,
                max_priority_fee_per_gas_per_blob_upper_bound: 5_000_000_000,
                max_priority_fee_per_gas_per_blob_decay_percent: 50,
                network_timeout: Duration::from_secs(4),
                ..TxManagerConfig::default()
            }
        );
    }

    /// The batcher starts with the configured throttle strategy and config, and with the off
    /// strategy when the throttle is disabled.
    #[test]
    fn throttle_controller_takes_the_configured_strategy_unless_disabled() {
        let step = BatcherConfig {
            throttle_strategy: ThrottleStrategy::Step,
            throttle: Some(ThrottleConfig {
                start_threshold_bytes: 42,
                ..ThrottleConfig::default()
            }),
            ..BatcherConfig::default()
        };
        let disabled = BatcherConfig { throttle: None, ..step.clone() };

        let controller = step.throttle_controller();
        assert_eq!(controller.strategy(), ThrottleStrategy::Step);
        assert_eq!(controller.config().start_threshold_bytes, 42);
        assert_eq!(disabled.throttle_controller().strategy(), ThrottleStrategy::Off);
    }
}
