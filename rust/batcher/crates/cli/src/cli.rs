//! Arguments and startup for the `batcher` binary.
//!
//! [MANTLE] Ported from Base's `base batcher` subcommand. Mantle runs one sequencer, so the
//! batcher reads one execution client (`--l2-eth-rpc`) and one kona-node (`--rollup-rpc`) in
//! place of Base's sequencer list, and has no shadow mode. The L1 signer is not a flag: it is
//! built at startup from the environment, with the variables of the op-succinct proposer (see
//! [`BatcherArgs::exec`]).

use std::{
    net::{IpAddr, SocketAddr},
    time::Duration,
};

use batcher_core::{ThrottleConfig, ThrottleStrategy};
use batcher_runtime::TokioRuntime;
use batcher_service::{BatcherConfig, BatcherService};
use batcher_tx_manager::SignerConfig;
use clap::Parser;
use tokio_util::sync::CancellationToken;
use url::Url;

/// [MANTLE] `--data-availability-type`: the encoder's DA types plus `auto`.
#[derive(Debug, Clone, Copy, PartialEq, Eq, clap::ValueEnum)]
pub enum DaTypeArg {
    /// EIP-4844 blobs.
    #[value(name = "blobs", alias = "blob")]
    Blobs,
    /// Calldata, one frame per transaction.
    Calldata,
    /// Blobs or calldata per submission, from L1 prices.
    Auto,
}

/// CLI arguments for the batcher.
#[derive(Parser, Clone, Debug)]
pub struct BatcherArgs {
    /// L1 HTTP RPC endpoint.
    #[arg(long = "l1-rpc-url", visible_aliases = ["l1", "l1-eth-rpc"], env = "BATCHER_L1_ETH_RPC")]
    pub l1_rpc_url: Url,

    /// [MANTLE] The sequencer's execution client (reth), which must expose the `debug`
    /// namespace: L2 blocks are read with `debug_getRawBlock`, and the DA limits are pushed to it
    /// with `miner_setMaxDASize` unless `--no-throttle` is set.
    #[arg(long = "l2-eth-rpc", env = "BATCHER_L2_ETH_RPC")]
    pub l2_eth_rpc: Url,

    /// [MANTLE] The sequencer's rollup node (kona-node): `optimism_rollupConfig` and
    /// `optimism_syncStatus`.
    #[arg(long = "rollup-rpc", env = "BATCHER_ROLLUP_RPC")]
    pub rollup_rpc: Url,

    /// Optional L1 `WebSocket` endpoint for new-block subscriptions.
    ///
    /// When provided, the batcher subscribes to new L1 block headers over this
    /// `WebSocket` connection to advance the pipeline's L1 head. Without it,
    /// polling is used exclusively.
    #[arg(long = "l1-ws-url", env = "BATCHER_L1_WS_URL")]
    pub l1_ws_url: Option<Url>,

    /// Polling interval in seconds.
    ///
    /// [MANTLE] Default 2, as the Go batcher's deployment (rde-v4 `OP_BATCHER_POLL_INTERVAL`).
    #[arg(long = "poll-interval", default_value = "2", env = "BATCHER_POLL_INTERVAL")]
    pub poll_interval_secs: u64,

    /// Timeout in seconds of the RPC calls to L1, the execution client and the rollup node.
    ///
    /// A call that times out is logged and retried like any other failed call, and the batcher
    /// keeps running. At startup, the reads that set it up retry until
    /// `--wait-node-sync-timeout`, then the batcher exits.
    #[arg(long = "network-timeout", default_value = "10", env = "BATCHER_NETWORK_TIMEOUT")]
    pub network_timeout_secs: u64,

    /// Maximum L1 blocks a channel may stay open.
    ///
    /// [MANTLE] Default 10, as the Go batcher's deployment (rde-v4
    /// `OP_BATCHER_MAX_CHANNEL_DURATION`).
    #[arg(
        long = "max-channel-duration",
        default_value = "10",
        env = "BATCHER_MAX_CHANNEL_DURATION"
    )]
    pub max_channel_duration: u64,

    /// L1 blocks subtracted from `max-channel-duration` for the close deadline.
    ///
    /// Must be smaller than `max-channel-duration`.
    ///
    /// [MANTLE] Default 2, as the Go batcher's deployment (rde-v4 `OP_BATCHER_SUB_SAFETY_MARGIN`).
    #[arg(long = "sub-safety-margin", default_value = "2", env = "BATCHER_SUB_SAFETY_MARGIN")]
    pub sub_safety_margin: u64,

    /// Optional soft target for stable bytes emitted by the compression stream.
    ///
    /// The reaching batch stays in the channel, then the channel closes.
    #[arg(long = "compressed-size-target", env = "BATCHER_COMPRESSED_SIZE_TARGET")]
    pub compressed_size_target: Option<usize>,

    /// Maximum number of blobs per L1 transaction (hard maximum: 6).
    #[arg(long = "max-blobs-per-tx", default_value = "6", env = "BATCHER_MAX_BLOBS_PER_TX")]
    pub max_blobs_per_tx: usize,

    /// Brotli quality (`0..=11`).
    #[arg(
        long = "brotli-quality",
        default_value_t = batcher_encoder::BrotliLevel::DEFAULT.as_u32() as u8,
        env = "BATCHER_BROTLI_QUALITY",
        value_parser = clap::value_parser!(u8).range(0..=11)
    )]
    pub brotli_quality: u8,

    /// Data availability mode for L1 submissions.
    ///
    /// Accepts `blobs` (default), `calldata`, or `auto` ([MANTLE], as Go op-batcher's): blobs
    /// or calldata per submission, whichever L1 prices make cheaper per byte.
    #[arg(
        long = "data-availability-type",
        default_value = "blobs",
        env = "BATCHER_DATA_AVAILABILITY_TYPE"
    )]
    pub da_type: DaTypeArg,

    /// Maximum number of in-flight (unconfirmed) transactions.
    #[arg(
        long = "max-pending-transactions",
        default_value = "1",
        env = "BATCHER_MAX_PENDING_TRANSACTIONS",
        value_parser = clap::builder::RangedU64ValueParser::<usize>::new().range(1..)
    )]
    pub max_pending_transactions: usize,

    /// Number of L1 confirmations before a tx is considered finalized.
    #[arg(long = "num-confirmations", default_value = "1", env = "BATCHER_NUM_CONFIRMATIONS")]
    pub num_confirmations: u64,

    /// Timeout before resubmitting a transaction (seconds).
    #[arg(
        long = "resubmission-timeout",
        default_value = "48",
        env = "BATCHER_RESUBMISSION_TIMEOUT"
    )]
    pub resubmission_timeout_secs: u64,

    /// Maximum retries when an RPC temporarily rejects an ordered nonce.
    #[arg(long = "publish-max-retries", default_value = "10", env = "BATCHER_PUBLISH_MAX_RETRIES")]
    pub publish_max_retries: usize,

    /// Delay between nonce-too-high publication retries.
    #[arg(
        long = "publish-retry-delay",
        default_value = "1s",
        env = "BATCHER_PUBLISH_RETRY_DELAY",
        value_parser = humantime::parse_duration
    )]
    pub publish_retry_delay: Duration,

    /// Minimum L1 priority fee per gas (in gwei) of calldata transactions. Accepts decimal
    /// strings (e.g. `0.01`).
    ///
    /// Used in place of the tip the L1 node suggests when that one is lower.
    #[arg(
        long = "min-tip-cap",
        default_value = "0",
        env = "BATCHER_MIN_TIP_CAP",
        value_parser = batcher_tx_manager::GweiParser::parse_value
    )]
    pub min_tip_cap: u128,

    /// Minimum L1 base fee (in gwei) the fee cap of calldata transactions is computed from.
    /// Accepts decimal strings (e.g. `0.25`).
    ///
    /// Used in place of the base fee of the latest L1 block when that one is lower.
    #[arg(
        long = "min-basefee",
        default_value = "0",
        env = "BATCHER_MIN_BASEFEE",
        value_parser = batcher_tx_manager::GweiParser::parse_value
    )]
    pub min_basefee: u128,

    /// Lowest `max_priority_fee_per_gas` per blob (in gwei) of blob transactions, which the
    /// first one starts at. Accepts decimal strings (e.g. `0.01`).
    #[arg(
        long = "max-priority-fee-per-gas-per-blob-lower-bound",
        default_value = "0.01",
        env = "BATCHER_MAX_PRIORITY_FEE_PER_GAS_PER_BLOB_LOWER_BOUND",
        value_parser = batcher_tx_manager::GweiParser::parse_value
    )]
    pub max_priority_fee_per_gas_per_blob_lower_bound: u128,

    /// Highest `max_priority_fee_per_gas` per blob (in gwei) of blob transactions. Accepts
    /// decimal strings (e.g. `10`).
    #[arg(
        long = "max-priority-fee-per-gas-per-blob-upper-bound",
        default_value = "10",
        env = "BATCHER_MAX_PRIORITY_FEE_PER_GAS_PER_BLOB_UPPER_BOUND",
        value_parser = batcher_tx_manager::GweiParser::parse_value
    )]
    pub max_priority_fee_per_gas_per_blob_upper_bound: u128,

    /// Share, in percent (`0..=100`), of the `max_priority_fee_per_gas` per blob of a landed
    /// blob transaction that the next blob transaction starts from. A lower value brings the
    /// blob fee back down faster after a spike.
    #[arg(
        long = "max-priority-fee-per-gas-per-blob-decay-percent",
        default_value = "90",
        env = "BATCHER_MAX_PRIORITY_FEE_PER_GAS_PER_BLOB_DECAY_PERCENT",
        value_parser = clap::value_parser!(u8).range(0..=100)
    )]
    pub max_priority_fee_per_gas_per_blob_decay_percent: u8,

    /// DA backlog in estimated compressed bytes from which the batcher throttles, lowering the
    /// DA limits it pushes to the `--l2-eth-rpc` execution client.
    #[arg(
        long = "throttle-start-threshold",
        default_value_t = ThrottleConfig::DEFAULT_START_THRESHOLD_BYTES,
        env = "BATCHER_THROTTLE_START_THRESHOLD"
    )]
    pub throttle_start_threshold: u64,

    /// DA backlog in estimated compressed bytes from which the batcher throttles the most,
    /// with the lowest DA limits. Must be above `--throttle-start-threshold`.
    #[arg(
        long = "throttle-full-threshold",
        default_value_t = ThrottleConfig::DEFAULT_FULL_THRESHOLD_BYTES,
        env = "BATCHER_THROTTLE_FULL_THRESHOLD"
    )]
    pub throttle_full_threshold: u64,

    /// Estimated compressed DA bytes allowed per block while not throttling. Throttling lowers
    /// it towards `--throttle-block-size-lower-limit`.
    #[arg(
        long = "throttle-block-size-upper-limit",
        default_value_t = ThrottleConfig::DEFAULT_BLOCK_SIZE_UPPER_LIMIT,
        env = "BATCHER_THROTTLE_BLOCK_SIZE_UPPER_LIMIT"
    )]
    pub throttle_block_size_upper_limit: u64,

    /// Estimated compressed DA bytes allowed per block at full throttle intensity. Must be
    /// above 0 and at most `--throttle-block-size-upper-limit`.
    #[arg(
        long = "throttle-block-size-lower-limit",
        default_value_t = ThrottleConfig::DEFAULT_BLOCK_SIZE_LOWER_LIMIT,
        env = "BATCHER_THROTTLE_BLOCK_SIZE_LOWER_LIMIT"
    )]
    pub throttle_block_size_lower_limit: u64,

    /// Estimated compressed DA bytes allowed per transaction while not throttling. Throttling
    /// lowers it towards `--throttle-tx-size-lower-limit`.
    #[arg(
        long = "throttle-tx-size-upper-limit",
        default_value_t = ThrottleConfig::DEFAULT_TX_SIZE_UPPER_LIMIT,
        env = "BATCHER_THROTTLE_TX_SIZE_UPPER_LIMIT"
    )]
    pub throttle_tx_size_upper_limit: u64,

    /// Estimated compressed DA bytes allowed per transaction at full throttle intensity. Must
    /// be above 0 and at most `--throttle-tx-size-upper-limit`.
    #[arg(
        long = "throttle-tx-size-lower-limit",
        default_value_t = ThrottleConfig::DEFAULT_TX_SIZE_LOWER_LIMIT,
        env = "BATCHER_THROTTLE_TX_SIZE_LOWER_LIMIT"
    )]
    pub throttle_tx_size_lower_limit: u64,

    /// How the throttle intensity, from 0 (highest DA limits) to 1 (lowest), grows with
    /// the DA backlog between `--throttle-start-threshold` and `--throttle-full-threshold`.
    ///
    /// `off` never throttles but, unlike `--no-throttle`, keeps pushing the highest DA
    /// limits to the `--l2-eth-rpc` execution client, so `admin_setThrottleController` can
    /// turn throttling on without a restart.
    #[arg(
        long = "throttle-strategy",
        default_value = "quadratic",
        env = "BATCHER_THROTTLE_STRATEGY"
    )]
    pub throttle_strategy: ThrottleStrategy,

    /// Disable DA throttling.
    ///
    /// The batcher never pushes DA limits to the `--l2-eth-rpc` execution client, however large
    /// its DA backlog grows.
    #[arg(long = "no-throttle", env = "BATCHER_NO_THROTTLE")]
    pub no_throttle: bool,

    /// Number of recent L1 blocks to inspect for a confirmed batcher transaction.
    ///
    /// With `--wait-node-sync`, recent nonce activity selects the L1 synchronization
    /// target within this window.
    /// It does not decode batches or change the L2 backfill cursor. A non-zero
    /// value requires `--wait-node-sync`.
    ///
    /// A value of 0 (default) disables the scan.
    #[arg(
        long = "check-recent-txs-depth",
        default_value = "0",
        value_parser = clap::value_parser!(u64).range(0..=128),
        env = "BATCHER_CHECK_RECENT_TXS_DEPTH"
    )]
    pub check_recent_txs_depth: u64,

    /// Maximum derivation payload carried in one calldata transaction.
    ///
    /// Includes the derivation-version prefix but excludes the signed transaction
    /// envelope. No-op for blob DA.
    ///
    /// [MANTLE] Default 120000, the Go batcher's `--max-l1-tx-size-bytes`, instead of Base's
    /// blob-sized frames: a batcher transaction is relayed by every L1 client's transaction
    /// pool, and geth's refuses transactions above 131072 bytes.
    #[arg(
        long = "max-calldata-size-bytes",
        default_value = "120000",
        env = "BATCHER_MAX_CALLDATA_SIZE_BYTES"
    )]
    pub max_calldata_size_bytes: usize,

    /// Bind address for the admin JSON-RPC API (default: 127.0.0.1).
    ///
    /// Only takes effect when `--admin-port` is also set.
    #[arg(long = "admin-addr", env = "BATCHER_ADMIN_ADDR", default_value = "127.0.0.1")]
    pub admin_addr: IpAddr,

    /// Port for the admin JSON-RPC API.
    ///
    /// When set, exposes `admin_startBatcher`, `admin_stopBatcher`,
    /// `admin_flushBatcher`, `admin_getThrottleController`, and related methods.
    /// When absent (default), the admin API is disabled.
    #[arg(long = "admin-port", env = "BATCHER_ADMIN_PORT")]
    pub admin_port: Option<u16>,

    /// Start in a stopped state, deferring batch submission until `admin_startBatcher` is called.
    ///
    /// The batcher connects to all endpoints and is fully observable but will not
    /// submit any batches until activated via the admin API. Useful for staged
    /// rollouts, controlled restarts, and debugging.
    #[arg(long = "stopped", env = "BATCHER_STOPPED")]
    pub stopped: bool,

    /// Block startup until the rollup node whose derivation the batcher follows has
    /// processed the selected L1 target.
    ///
    /// By default the target is the current L1 head. `--check-recent-txs-depth`
    /// may select an earlier target from the configured window.
    #[arg(long = "wait-node-sync", env = "BATCHER_WAIT_NODE_SYNC")]
    pub wait_node_sync: bool,

    /// Budget for retrying one-shot startup RPCs, and the maximum seconds to wait for the
    /// rollup node the batcher follows to report sync when `--wait-node-sync` is set.
    /// On expiry the service exits with an error rather than hanging
    /// indefinitely. Default: 600 seconds (10 minutes).
    #[arg(
        long = "wait-node-sync-timeout",
        default_value = "600",
        env = "BATCHER_WAIT_NODE_SYNC_TIMEOUT"
    )]
    pub wait_node_sync_timeout_secs: u64,

    /// Keep the configured DA type when throttling.
    ///
    /// By default, throttling forces blob submissions even for calldata-configured
    /// batchers. This flag is a no-op when blob DA is already configured.
    #[arg(long = "no-force-blobs-when-throttling", env = "BATCHER_NO_FORCE_BLOBS_WHEN_THROTTLING")]
    pub no_force_blobs_when_throttling: bool,
}

impl BatcherArgs {
    /// Convert CLI arguments into a [`BatcherConfig`], without its signer.
    pub fn into_config(self, metrics_enabled: bool) -> eyre::Result<BatcherConfig> {
        // Blob frames use the full protocol packing limit. Calldata reserves
        // one byte for the derivation version outside the encoded frame.
        let calldata_frame_size = self.max_calldata_size_bytes.saturating_sub(1);
        let blob_frame_size = batcher_encoder::EncoderConfig::MAX_BLOB_FRAME_SIZE;
        // [MANTLE] `auto` starts on blobs with blob-sized frames, and cuts calldata frames at
        // the calldata cap when L1 prices pick calldata.
        let (da_type, max_frame_size, max_calldata_frame_size) = match self.da_type {
            DaTypeArg::Blobs => (batcher_encoder::DaType::Blob, blob_frame_size, None),
            DaTypeArg::Calldata => (batcher_encoder::DaType::Calldata, calldata_frame_size, None),
            DaTypeArg::Auto => {
                (batcher_encoder::DaType::Blob, blob_frame_size, Some(calldata_frame_size))
            }
        };

        let brotli_level = batcher_encoder::BrotliLevel::from_u8(self.brotli_quality)
            .expect("clap restricts Brotli quality to 0..=11");
        let encoder_config = batcher_encoder::EncoderConfig {
            compressed_size_target: self.compressed_size_target,
            max_frame_size,
            max_channel_duration: self.max_channel_duration,
            sub_safety_margin: self.sub_safety_margin,
            max_blobs_per_tx: self.max_blobs_per_tx,
            da_type,
            brotli_level,
            max_calldata_frame_size,
        };

        // Fail at startup, before constructing the service or accepting blocks.
        encoder_config.validate()?;
        Ok(BatcherConfig {
            l1_rpc_url: self.l1_rpc_url,
            l1_ws_url: self.l1_ws_url,
            l2_eth_rpc_url: self.l2_eth_rpc,
            rollup_rpc_url: self.rollup_rpc,
            // [MANTLE] Built from the environment in `exec`, which can await a KMS.
            signer: None,
            metrics_enabled,
            poll_interval: Duration::from_secs(self.poll_interval_secs),
            network_timeout: Duration::from_secs(self.network_timeout_secs),
            encoder_config,
            max_pending_transactions: self.max_pending_transactions,
            num_confirmations: self.num_confirmations,
            resubmission_timeout: Duration::from_secs(self.resubmission_timeout_secs),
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
            throttle: if self.no_throttle {
                None
            } else {
                Some(ThrottleConfig {
                    start_threshold_bytes: self.throttle_start_threshold,
                    full_threshold_bytes: self.throttle_full_threshold,
                    max_intensity: 1.0,
                    block_size_lower_limit: self.throttle_block_size_lower_limit,
                    block_size_upper_limit: self.throttle_block_size_upper_limit,
                    tx_size_lower_limit: self.throttle_tx_size_lower_limit,
                    tx_size_upper_limit: self.throttle_tx_size_upper_limit,
                })
            },
            throttle_strategy: self.throttle_strategy,
            check_recent_txs_depth: self.check_recent_txs_depth,
            admin_addr: self.admin_port.map(|port| SocketAddr::new(self.admin_addr, port)),
            stopped: self.stopped,
            wait_node_sync: self.wait_node_sync,
            wait_node_sync_timeout: Duration::from_secs(self.wait_node_sync_timeout_secs),
            force_blobs_when_throttling: !self.no_force_blobs_when_throttling,
            da_auto: self.da_type == DaTypeArg::Auto,
        })
    }

    /// Execute the batcher until `cancellation` is cancelled.
    ///
    /// [MANTLE] The L1 signer comes from the environment, with the op-succinct proposer's
    /// variables and rules ([`SignerConfig::from_env`]): exactly one of GCP KMS
    /// (`HSM_API_NAME` + `HSM_CREDENTIALS`, or the `GOOGLE_*` keyring variables), AWS KMS
    /// (`L1_SIGNER_AWS_KMS_KEY_ID`) or `PRIVATE_KEY`. A KMS key signs a probe digest before the
    /// batcher starts.
    pub async fn exec(
        self,
        metrics_enabled: bool,
        cancellation: CancellationToken,
    ) -> eyre::Result<()> {
        let mut config = self.into_config(metrics_enabled)?;
        config.signer = Some(SignerConfig::from_env().await?);
        let rt = TokioRuntime::with_token(cancellation.clone());

        let setup = BatcherService::new(config).setup(rt);
        let ready = tokio::select! {
            ready = setup => ready?,
            () = cancellation.cancelled() => return Ok(()),
        };
        ready.run().await
    }
}

#[cfg(test)]
mod tests {
    use clap::Parser;

    use super::*;

    fn base_args() -> Vec<&'static str> {
        vec![
            "batcher",
            "--l1-rpc-url",
            "http://localhost:8545",
            "--l2-eth-rpc",
            "http://localhost:9545",
            "--rollup-rpc",
            "http://localhost:7545",
        ]
    }

    fn parse_cli(extra: &[&'static str]) -> BatcherArgs {
        let mut args = base_args();
        args.extend_from_slice(extra);
        BatcherArgs::try_parse_from(args).expect("CLI should parse")
    }

    /// [MANTLE] The CLI carries no signer: `exec` builds it from the environment.
    #[test]
    fn into_config_leaves_the_signer_to_exec() {
        assert!(parse_cli(&[]).into_config(false).unwrap().signer.is_none());
    }

    /// [MANTLE] The two endpoints of the single sequencer reach the config.
    #[test]
    fn into_config_takes_the_execution_client_and_the_rollup_node() {
        let config = parse_cli(&[]).into_config(false).unwrap();
        assert_eq!(config.l2_eth_rpc_url.as_str(), "http://localhost:9545/");
        assert_eq!(config.rollup_rpc_url.as_str(), "http://localhost:7545/");
    }

    /// Without flags the batcher runs blobs at full blob frames and Brotli quality 9, picks the
    /// quadratic throttle strategy, starts running and does not wait for the node to sync.
    #[test]
    fn into_config_applies_the_defaults() {
        let cli = parse_cli(&[]);
        let config = cli.into_config(false).expect("config should build");

        assert!(!config.stopped);
        assert!(!config.wait_node_sync);
        assert_eq!(config.network_timeout, Duration::from_secs(10));
        // [MANTLE] The Go batcher deployment's values (rde-v4).
        assert_eq!(config.poll_interval, Duration::from_secs(2));
        assert_eq!(config.encoder_config.max_channel_duration, 10);
        assert_eq!(config.encoder_config.sub_safety_margin, 2);
        assert_eq!(config.num_confirmations, 1);
        assert_eq!(config.min_tip_cap, 0);
        assert_eq!(config.min_basefee, 0);
        assert_eq!(config.max_priority_fee_per_gas_per_blob_lower_bound, 10_000_000);
        assert_eq!(config.max_priority_fee_per_gas_per_blob_upper_bound, 10_000_000_000);
        assert_eq!(config.max_priority_fee_per_gas_per_blob_decay_percent, 90);
        assert_eq!(config.throttle_strategy, ThrottleStrategy::Quadratic);

        assert_eq!(config.encoder_config.da_type, batcher_encoder::DaType::Blob);
        assert_eq!(
            config.encoder_config.max_frame_size,
            batcher_encoder::EncoderConfig::MAX_BLOB_FRAME_SIZE
        );
        assert_eq!(config.encoder_config.brotli_level, batcher_encoder::BrotliLevel::Brotli9);
    }

    /// A Brotli quality above 11, the encoder's highest level, is refused at parse time.
    #[test]
    fn cli_rejects_brotli_quality_out_of_range() {
        let mut args = base_args();
        args.extend_from_slice(["--brotli-quality", "12"].as_slice());

        assert!(BatcherArgs::try_parse_from(args).is_err());
    }

    /// A blob fee decay above 100% would raise the blob fee each time a transaction lands, so
    /// it is refused at parse time.
    #[test]
    fn cli_rejects_blob_fee_decay_percent_above_a_hundred() {
        let mut args = base_args();
        args.extend_from_slice(
            ["--max-priority-fee-per-gas-per-blob-decay-percent", "101"].as_slice(),
        );

        let error = BatcherArgs::try_parse_from(args).unwrap_err();
        assert_eq!(error.kind(), clap::error::ErrorKind::ValueValidation);
    }

    /// Zero in-flight transactions would mean the batcher never submits, so reject it at parse
    /// time.
    #[test]
    fn cli_rejects_zero_max_pending_transactions() {
        let mut args = base_args();
        args.extend_from_slice(["--max-pending-transactions", "0"].as_slice());

        let error = BatcherArgs::try_parse_from(args).unwrap_err();
        assert_eq!(error.kind(), clap::error::ErrorKind::ValueValidation);
    }

    /// [MANTLE] Without `--max-calldata-size-bytes`, a calldata batcher's transactions carry at
    /// most 120000 bytes, like the Go batcher's.
    #[test]
    fn calldata_frames_default_to_the_go_batcher_size() {
        let cli = parse_cli(&["--data-availability-type", "calldata"]);
        let config = cli.into_config(false).expect("config should build");

        assert_eq!(config.encoder_config.max_frame_size, 119_999);
    }

    /// [MANTLE] `auto` starts on blobs with blob-sized frames, cuts calldata frames at the
    /// calldata cap, and runs the L1 price poller.
    #[test]
    fn auto_cuts_blob_and_calldata_frames_at_their_own_size() {
        let config = parse_cli(&["--data-availability-type", "auto"]).into_config(false).unwrap();

        assert!(config.da_auto);
        assert_eq!(config.encoder_config.da_type, batcher_encoder::DaType::Blob);
        assert_eq!(
            config.encoder_config.max_frame_size,
            batcher_encoder::EncoderConfig::MAX_BLOB_FRAME_SIZE
        );
        assert_eq!(config.encoder_config.max_calldata_frame_size, Some(119_999));
        assert_eq!(config.encoder_config.calldata_frame_size(), 119_999);
    }

    /// [MANTLE] Only `auto` runs the L1 price poller.
    #[test]
    fn only_auto_chooses_the_da_type_from_prices() {
        for da_type in ["blobs", "calldata"] {
            let config =
                parse_cli(&["--data-availability-type", da_type]).into_config(false).unwrap();
            assert!(!config.da_auto, "{da_type}");
            assert_eq!(config.encoder_config.max_calldata_frame_size, None, "{da_type}");
        }
    }

    /// A calldata batcher's frame size is its calldata cap minus the derivation version byte.
    #[test]
    fn into_config_reserves_derivation_prefix_from_calldata_size_cap() {
        let cli = parse_cli(&[
            "--data-availability-type",
            "calldata",
            "--max-calldata-size-bytes",
            "130000",
        ]);
        let config = cli.into_config(false).expect("config should build");

        assert_eq!(config.encoder_config.max_frame_size, 129_999);
    }

    /// Every encoder, submission, throttle, startup and admin flag reaches the config, so no
    /// operator flag is silently ignored.
    #[test]
    fn into_config_applies_the_operator_flags() {
        let cli = parse_cli(&[
            "--data-availability-type",
            "calldata",
            "--compressed-size-target",
            "1000",
            "--max-blobs-per-tx",
            "3",
            "--brotli-quality",
            "5",
            "--publish-max-retries",
            "7",
            "--publish-retry-delay",
            "3s",
            "--min-tip-cap",
            "0.01",
            "--min-basefee",
            "1.5",
            "--max-priority-fee-per-gas-per-blob-lower-bound",
            "0.02",
            "--max-priority-fee-per-gas-per-blob-upper-bound",
            "5",
            "--max-priority-fee-per-gas-per-blob-decay-percent",
            "50",
            "--max-channel-duration",
            "10",
            "--sub-safety-margin",
            "4",
            "--max-pending-transactions",
            "4",
            "--num-confirmations",
            "3",
            "--resubmission-timeout",
            "30",
            "--poll-interval",
            "2",
            "--network-timeout",
            "3",
            "--throttle-start-threshold",
            "500000",
            "--throttle-full-threshold",
            "800000",
            "--throttle-strategy",
            "linear",
            "--throttle-block-size-upper-limit",
            "900000",
            "--throttle-block-size-lower-limit",
            "40000",
            "--throttle-tx-size-upper-limit",
            "300000",
            "--throttle-tx-size-lower-limit",
            "3000",
            "--check-recent-txs-depth",
            "16",
            "--wait-node-sync-timeout",
            "60",
            "--admin-addr",
            "0.0.0.0",
            "--admin-port",
            "7000",
            "--l1-ws-url",
            "ws://localhost:8546",
            "--stopped",
            "--wait-node-sync",
        ]);
        let config = cli.into_config(false).expect("config should build");

        assert_eq!(config.encoder_config.da_type, batcher_encoder::DaType::Calldata);
        assert_eq!(config.encoder_config.compressed_size_target, Some(1000));
        assert_eq!(config.encoder_config.max_blobs_per_tx, 3);
        assert_eq!(config.encoder_config.brotli_level, batcher_encoder::BrotliLevel::Brotli5);
        assert_eq!(config.publish_max_retries, 7);
        assert_eq!(config.publish_retry_delay, Duration::from_secs(3));
        assert_eq!(config.min_tip_cap, 10_000_000);
        assert_eq!(config.min_basefee, 1_500_000_000);
        assert_eq!(config.max_priority_fee_per_gas_per_blob_lower_bound, 20_000_000);
        assert_eq!(config.max_priority_fee_per_gas_per_blob_upper_bound, 5_000_000_000);
        assert_eq!(config.max_priority_fee_per_gas_per_blob_decay_percent, 50);
        assert_eq!(config.encoder_config.max_channel_duration, 10);
        assert_eq!(config.encoder_config.sub_safety_margin, 4);
        assert_eq!(config.max_pending_transactions, 4);
        assert_eq!(config.num_confirmations, 3);
        assert_eq!(config.resubmission_timeout, Duration::from_secs(30));
        assert_eq!(config.poll_interval, Duration::from_secs(2));
        assert_eq!(config.network_timeout, Duration::from_secs(3));
        let throttle = config.throttle.expect("the throttle is on");
        assert_eq!(throttle.start_threshold_bytes, 500_000);
        assert_eq!(throttle.full_threshold_bytes, 800_000);
        assert_eq!(throttle.block_size_upper_limit, 900_000);
        assert_eq!(throttle.block_size_lower_limit, 40_000);
        assert_eq!(throttle.tx_size_upper_limit, 300_000);
        assert_eq!(throttle.tx_size_lower_limit, 3_000);
        assert_eq!(config.throttle_strategy, ThrottleStrategy::Linear);
        assert_eq!(config.check_recent_txs_depth, 16);
        assert_eq!(config.wait_node_sync_timeout, Duration::from_secs(60));
        assert_eq!(config.admin_addr, Some(SocketAddr::new(IpAddr::from([0, 0, 0, 0]), 7000)));
        assert_eq!(config.l1_ws_url.expect("a WebSocket URL").as_str(), "ws://localhost:8546/");
        assert!(config.stopped);
        assert!(config.wait_node_sync);
    }

    /// Parsing fails without `--l1-rpc-url`, `--l2-eth-rpc` or `--rollup-rpc`.
    #[test]
    fn cli_requires_the_l1_rpc_the_execution_client_and_the_rollup_node() {
        let args = base_args();
        for flag in ["--l1-rpc-url", "--l2-eth-rpc", "--rollup-rpc"] {
            let position = args.iter().position(|arg| *arg == flag).unwrap();
            let mut without = args.clone();
            without.drain(position..position + 2);

            let error = BatcherArgs::try_parse_from(without).unwrap_err();

            assert_eq!(error.kind(), clap::error::ErrorKind::MissingRequiredArgument, "{flag}");
        }
    }

    /// The DA throttle is on unless `--no-throttle` is set, even with `--throttle-strategy off`.
    #[test]
    fn only_no_throttle_disables_the_da_throttle() {
        assert!(parse_cli(&[]).into_config(false).unwrap().throttle.is_some());
        assert!(parse_cli(&["--no-throttle"]).into_config(false).unwrap().throttle.is_none());

        let off = parse_cli(&["--throttle-strategy", "off"]).into_config(false).unwrap();
        assert!(off.throttle.is_some());
        assert_eq!(off.throttle_strategy, ThrottleStrategy::Off);
    }

    /// Throttling forces blobs unless `--no-force-blobs-when-throttling` is set.
    #[test]
    fn no_force_blobs_when_throttling_turns_blob_forcing_off() {
        assert!(parse_cli(&[]).into_config(false).unwrap().force_blobs_when_throttling);
        let cli = parse_cli(&["--no-force-blobs-when-throttling"]);
        assert!(!cli.into_config(false).unwrap().force_blobs_when_throttling);
    }
}
