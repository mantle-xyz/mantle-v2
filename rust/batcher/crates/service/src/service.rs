//! Batcher service startup and wiring.

use std::{future::Future, sync::Arc, task::Poll, time::Duration};

use alloy_network::Ethereum;
use alloy_provider::{Provider, ProviderBuilder, ProviderLayer, RootProvider};
use backon::Retryable;
use batcher_admin::AdminServer;
use batcher_balance_monitor::BalanceMonitorLayer;
use batcher_core::{AdminHandle, BatchDriver, BatchDriverInputs, DaSubmissionSize, DaThrottle};
use batcher_encoder::{BatchEncoder, BatcherMetrics};
use batcher_retry::{DEFAULT_UNBOUNDED_MAX_DELAY, RetryConfig};
use batcher_runtime::TokioRuntime;
use batcher_source::{HybridL1HeadSource, PollingBlockSource};
use batcher_tx_manager::{BaseTxMetrics, SimpleTxManager};
use futures::{
    FutureExt, StreamExt, TryFutureExt,
    future::BoxFuture,
    stream::{self, BoxStream, FuturesUnordered},
};
use kona_genesis::RollupConfig;
use tokio::sync::{mpsc, watch};
use tokio_util::sync::CancellationToken;
use tracing::{info, warn};
use url::Url;

use crate::{
    BatcherConfig, DaPricePoller, DerivationStatusPoller, DerivationStatusProvider,
    MAX_CHECK_RECENT_TXS_DEPTH, RecentTxSyncTarget, RollupNode, RollupNodeApiClient,
    RpcClientBuilder, RpcL1HeadPollingSource, RpcPollingSource, SystemConfigBatcher,
    ThrottlePusher,
};

const WEI_PER_ETHER: f64 = 1_000_000_000_000_000_000.0;

/// The driver [`BatcherService::setup`] builds, which [`ReadyBatcher::run`] runs.
pub type ServiceDriver = BatchDriver<
    TokioRuntime,
    BatchEncoder,
    PollingBlockSource<RpcPollingSource, TokioRuntime>,
    SimpleTxManager<RootProvider>,
    HybridL1HeadSource<RpcL1HeadPollingSource>,
>;

/// A background task of the batcher, paired with its name for logs and errors.
/// [`ReadyBatcher::run`] awaits them all.
pub type BackgroundTask = (&'static str, BoxFuture<'static, eyre::Result<()>>);

/// A fully-initialised batcher ready to run the submission loop.
///
/// Created by [`BatcherService::setup`]. All connections are live and the
/// rollup config has been fetched. Call [`run`](Self::run) to enter the
/// main driver loop, or spawn it in a background task for in-process use.
#[derive(derive_more::Debug)]
pub struct ReadyBatcher {
    #[debug(skip)]
    driver: ServiceDriver,
    #[debug(skip)]
    admin_server: Option<AdminServer>,
    #[debug(skip)]
    background_tasks: Vec<BackgroundTask>,
    #[debug(skip)]
    cancellation: CancellationToken,
}

impl ReadyBatcher {
    /// Run the batch submission loop until the runtime is cancelled.
    ///
    /// The driver and the background tasks run until either exits, which cancels the others.
    /// All are then awaited, so the driver always completes its shutdown drain. A background
    /// task exiting is an error; the driver error takes precedence.
    pub async fn run(self) -> eyre::Result<()> {
        info!("batcher driver running");
        let Self { driver, admin_server, background_tasks, cancellation } = self;
        let run_driver = async {
            let result = driver.run().await;
            cancellation.cancel();
            result
        };
        let watch_background_tasks = async {
            let mut background_tasks = background_tasks
                .into_iter()
                .map(|(task_name, task)| async move { (task_name, task.await) })
                .collect::<FuturesUnordered<_>>();
            let result = tokio::select! {
                biased;
                () = cancellation.cancelled() => Ok(()),
                Some((task_name, result)) = background_tasks.next(), if !background_tasks.is_empty() => {
                    match result {
                        Ok(()) => Err(eyre::eyre!("{task_name} exited unexpectedly")),
                        Err(error) => Err(eyre::eyre!("{task_name} failed: {error}")),
                    }
                }
            };
            cancellation.cancel();

            while let Some((task_name, result)) = background_tasks.next().await {
                if let Err(error) = result {
                    warn!(
                        task = task_name,
                        error = %error,
                        "background task failed during shutdown"
                    );
                }
            }
            result
        };
        let watch_admin = async {
            let Some(admin) = admin_server.as_ref() else { return };
            tokio::select! {
                () = admin.stopped() => {
                    warn!("admin server stopped unexpectedly; batcher continues without admin API");
                }
                () = cancellation.cancelled() => {}
            }
        };

        let (driver_result, background_result, ()) =
            tokio::join!(run_driver, watch_background_tasks, watch_admin);
        driver_result?;
        background_result?;
        info!("batcher service shutting down");
        Ok(())
    }
}

/// The batcher service.
///
/// Wires the encoder, block source, L1 head source, transaction manager, and driver.
/// Call [`setup`](Self::setup) to initialise all components, then call
/// [`ReadyBatcher::run`] to enter the submission loop.
#[derive(Debug)]
pub struct BatcherService {
    /// Full batcher configuration.
    config: BatcherConfig,
}

impl BatcherService {
    /// Create a new [`BatcherService`] from the given configuration.
    pub const fn new(config: BatcherConfig) -> Self {
        Self { config }
    }

    /// Build the live L1 head stream for the given optional L1 `WebSocket` URL.
    ///
    /// When `url` is `Some`, connects a dedicated WS provider, subscribes to new L1
    /// block headers and streams their block numbers. The stream owns the provider, so
    /// the connection lives as long as the stream does.
    ///
    /// When `url` is `None`, or if connecting or subscribing fails or outlasts
    /// `network_timeout`, returns a stream that never yields so that [`HybridL1HeadSource`]
    /// relies on polling alone.
    ///
    /// `l1_head_subscription_active` is 1 while the subscription streams heads, and 0 once
    /// the batcher relies on polling alone.
    async fn build_l1_head_stream(
        url: Option<&Url>,
        network_timeout: Duration,
    ) -> BoxStream<'static, u64> {
        let active = BatcherMetrics::l1_head_subscription_active();
        active.set(0.0);

        let Some(url) = url else {
            return stream::pending().boxed();
        };

        // The origin only: a hosted endpoint carries its API key in the path.
        let origin = url.origin().ascii_serialization();
        let connect = ProviderBuilder::new().connect(url.as_str());
        let ws_provider = match tokio::time::timeout(network_timeout, connect).await {
            Ok(Ok(provider)) => provider,
            Ok(Err(error)) => {
                warn!(error = %error, l1_ws = %origin, "failed to connect L1 WS provider; falling back to polling");
                return stream::pending().boxed();
            }
            Err(_) => {
                warn!(l1_ws = %origin, timeout = ?network_timeout, "L1 WS provider did not connect in time; falling back to polling");
                return stream::pending().boxed();
            }
        };

        let subscribe = ws_provider.subscribe_blocks();
        let sub = match tokio::time::timeout(network_timeout, subscribe).await {
            Ok(Ok(sub)) => sub,
            Ok(Err(error)) => {
                warn!(error = %error, l1_ws = %origin, "failed to subscribe to new L1 blocks; falling back to polling");
                return stream::pending().boxed();
            }
            Err(_) => {
                warn!(l1_ws = %origin, timeout = ?network_timeout, "L1 WS provider did not subscribe in time; falling back to polling");
                return stream::pending().boxed();
            }
        };

        active.set(1.0);
        sub.into_stream()
            .map(move |header| {
                // Capture the provider: dropping it closes the connection and ends the stream.
                let _keep_alive = &ws_provider;
                header.number
            })
            // Mark the subscription down once alloy gives up reconnecting and the stream ends.
            .chain(stream::poll_fn(move |_| {
                active.set(0.0);
                Poll::Ready(None)
            }))
            .boxed()
    }

    /// Retry a one-shot startup RPC until it succeeds or `timeout` elapses.
    ///
    /// Uses [`RetryConfig`] for exponential backoff with jitter.
    async fn rpc_retry<T, E, F, Fut>(
        op: &'static str,
        retry: RetryConfig,
        timeout: Duration,
        f: F,
    ) -> eyre::Result<T>
    where
        F: FnMut() -> Fut,
        Fut: Future<Output = Result<T, E>>,
        E: std::fmt::Display,
    {
        let attempt = f.retry(retry.to_backoff_builder()).notify(|error, delay| {
            warn!(
                error = %error,
                op,
                backoff_ms = delay.as_millis(),
                "startup RPC failed, backing off"
            );
        });
        match tokio::time::timeout(timeout, attempt).await {
            Ok(Ok(value)) => Ok(value),
            Ok(Err(error)) => Err(eyre::eyre!("{op} failed: {error}")),
            Err(_) => Err(eyre::eyre!("{op} timed out after {timeout:?}")),
        }
    }

    /// Block until the rollup node has processed `target_l1`, or until `timeout` elapses.
    ///
    /// RPC errors use exponential backoff capped at [`DEFAULT_UNBOUNDED_MAX_DELAY`].
    async fn wait_for_node_sync(
        rollup_node: &RollupNode,
        target_l1: u64,
        poll_interval: Duration,
        timeout: Duration,
    ) -> eyre::Result<()> {
        info!(
            target_l1 = %target_l1,
            timeout_secs = %timeout.as_secs(),
            "waiting for rollup node to process L1 target"
        );
        let wait = async {
            let mut error_backoff = poll_interval;
            loop {
                match rollup_node.client().sync_status().await {
                    Ok(status) if status.current_l1.number >= target_l1 => {
                        info!(
                            current_l1 = %status.current_l1.number,
                            unsafe_l2 = %status.unsafe_l2.block_info.number,
                            local_safe_l2 = %status.local_safe_l2.block_info.number,
                            "rollup node reports sync, proceeding with batcher startup"
                        );
                        return;
                    }
                    Ok(status) => {
                        error_backoff = poll_interval;
                        info!(
                            target_l1 = %target_l1,
                            current_l1 = %status.current_l1.number,
                            "rollup node not yet synced, waiting"
                        );
                        tokio::time::sleep(poll_interval).await;
                    }
                    Err(error) => {
                        warn!(
                            error = %error,
                            backoff_ms = error_backoff.as_millis(),
                            "optimism_syncStatus RPC failed during wait, backing off"
                        );
                        tokio::time::sleep(error_backoff).await;
                        error_backoff = (error_backoff * 2).min(DEFAULT_UNBOUNDED_MAX_DELAY);
                    }
                }
            }
        };
        tokio::time::timeout(timeout, wait)
            .await
            .map_err(|_| eyre::eyre!("wait_for_node_sync timed out"))
    }

    /// Spawns one [`ThrottlePusher`] per sequencer, so that the block builder of a sequencer
    /// that becomes the leader already applies the DA limits `throttle` publishes.
    ///
    /// [MANTLE] Called with the one execution client of Mantle's single sequencer.
    fn spawn_throttle_pushers(
        sequencer_urls: &[Url],
        throttle: &DaThrottle,
        runtime: &TokioRuntime,
        client_builder: RpcClientBuilder,
    ) -> eyre::Result<Vec<BackgroundTask>> {
        sequencer_urls
            .iter()
            .map(|url| {
                let pusher = ThrottlePusher::new(url, throttle.subscribe(), client_builder)?;
                let handle = tokio::spawn(pusher.run(runtime.clone()));
                Ok(("throttle pusher", handle.err_into().map(Result::flatten).boxed()))
            })
            .collect()
    }

    /// [MANTLE] Refuses a rollup config this batcher's output would be lost under.
    ///
    /// kona derives blob data only when the raw `ecotone_time` field is set and reached
    /// (`kona/crates/protocol/derive/src/sources/ethereum.rs`): without it every blob batch
    /// would be skipped. A config without Mantle hardforks is not a Mantle chain.
    fn check_mantle_rollup_config(rollup_config: &RollupConfig) -> eyre::Result<()> {
        if rollup_config.hardforks.ecotone_time.is_none() {
            eyre::bail!(
                "rollup config has no ecotone_time: kona-node would ignore blob batches; \
                 regenerate the rollup config with AlignOpWithMantle"
            );
        }
        if !rollup_config.is_mantle() {
            eyre::bail!(
                "rollup config has no Mantle hardforks: refusing to run on a non-Mantle chain"
            );
        }
        Ok(())
    }

    /// Initialise all batcher components and return a [`ReadyBatcher`].
    ///
    /// Requires a signer, fetches the rollup config from the kona-node, whose batch inbox the
    /// batcher posts to, checks that it is a Mantle config kona derives blobs from and that
    /// Arsia is active at the next L2 block, checks that the signer is the batcher the L1
    /// `SystemConfig` authorizes, and constructs the driver. One-shot startup RPCs retry with
    /// exponential backoff until [`BatcherConfig::wait_node_sync_timeout`]. Returns an error if
    /// any of those steps fail.
    ///
    /// The background tasks spawned here stop when `runtime` is cancelled. A failed setup
    /// cancels `runtime`.
    pub async fn setup(self, runtime: TokioRuntime) -> eyre::Result<ReadyBatcher> {
        // Cancels the runtime if setup fails, which stops the background tasks spawned so far.
        let cancel_on_failure = runtime.token().clone().drop_guard();
        let mut background_tasks = Vec::new();
        self.config.encoder_config.validate()?;
        let tx_manager_config = self.config.tx_manager_config();
        tx_manager_config.validate()?;
        if let Some(throttle) = &self.config.throttle {
            throttle.validate()?;
        }

        if self.config.poll_interval.is_zero() {
            eyre::bail!("poll_interval must be greater than zero");
        }
        if self.config.max_pending_transactions == 0 {
            eyre::bail!(
                "max_pending_transactions must be greater than zero: the batcher would never \
                 submit a transaction"
            );
        }
        if self.config.stopped && self.config.admin_addr.is_none() {
            eyre::bail!(
                "--stopped requires --admin-port: the batcher would start stopped with no way to \
                 start it because the admin JSON-RPC server is not enabled"
            );
        }
        if self.config.check_recent_txs_depth > MAX_CHECK_RECENT_TXS_DEPTH {
            eyre::bail!(
                "check_recent_txs_depth {} exceeds maximum of {}",
                self.config.check_recent_txs_depth,
                MAX_CHECK_RECENT_TXS_DEPTH,
            );
        }
        if self.config.check_recent_txs_depth > 0 && !self.config.wait_node_sync {
            eyre::bail!("check_recent_txs_depth requires wait_node_sync");
        }
        // [MANTLE] Without it, an `auto` batcher would cut blob-sized calldata frames.
        if self.config.da_auto && self.config.encoder_config.max_calldata_frame_size.is_none() {
            eyre::bail!("DA type auto requires a calldata frame size (max_calldata_frame_size)");
        }
        let client_builder = RpcClientBuilder::new(self.config.network_timeout);
        // [MANTLE] One sequencer: its kona-node, and its execution client for the blocks.
        let rollup_node = RollupNode::new(&self.config.rollup_rpc_url, client_builder)?;

        let signer_config = self
            .config
            .signer
            .clone()
            .ok_or_else(|| eyre::eyre!("signer must be set before starting"))?;
        let signer_address = signer_config.address();

        info!(
            l1_ws = self.config.l1_ws_url.as_ref().map(|url| url.origin().ascii_serialization()),
            "starting batcher service"
        );

        let retry = RetryConfig::unbounded(self.config.poll_interval, DEFAULT_UNBOUNDED_MAX_DELAY);
        let rpc_timeout = self.config.wait_node_sync_timeout;

        let l2_provider =
            Arc::new(client_builder.provider::<Ethereum>(&self.config.l2_eth_rpc_url)?);

        let rollup_config = Arc::new(
            Self::rpc_retry("optimism_rollupConfig", retry, rpc_timeout, || {
                rollup_node.client().rollup_config()
            })
            .await?,
        );

        let batch_inbox = rollup_config.batch_inbox_address;
        info!(inbox = %batch_inbox, "rollup config loaded");
        Self::check_mantle_rollup_config(&rollup_config)?;

        let l1_provider: RootProvider = client_builder.provider(&self.config.l1_rpc_url)?;

        // Derivation ignores batches from any other sender, so a wrong signer would only burn L1
        // fees.
        let system_config = rollup_config.l1_system_config_address;
        let batcher_hash = Self::rpc_retry("system-config-batcher", retry, rpc_timeout, || {
            SystemConfigBatcher::fetch(&l1_provider, system_config)
        })
        .await?;
        if batcher_hash != signer_address.into_word() {
            eyre::bail!(
                "signer {signer_address} is not the batcher {batcher_hash} authorized by the L1 \
                 SystemConfig at {system_config}"
            );
        }

        // Recent transactions only select an L1 synchronization target.
        // They never advance the L2 backfill cursor.
        if self.config.wait_node_sync {
            let target_l1 = if self.config.check_recent_txs_depth > 0 {
                Self::rpc_retry("recent-tx-sync-target", retry, rpc_timeout, || {
                    RecentTxSyncTarget::find(
                        &l1_provider,
                        signer_address,
                        self.config.check_recent_txs_depth,
                    )
                })
                .await?
            } else {
                Self::rpc_retry("l1-sync-target", retry, rpc_timeout, || {
                    l1_provider.get_block_number()
                })
                .await?
            };
            Self::wait_for_node_sync(
                &rollup_node,
                target_l1,
                self.config.poll_interval,
                self.config.wait_node_sync_timeout,
            )
            .await?;
        }

        // Channel duration is measured from this tip, not from L1 block 0.
        let initial_l1_head =
            Self::rpc_retry("l1-head", retry, rpc_timeout, || l1_provider.get_block_number())
                .await?;

        let initial_derivation_status =
            Self::rpc_retry("optimism_syncStatus", retry, rpc_timeout, || async {
                match rollup_node.derivation_status().await {
                    Ok(status) if status.lacks_safe_head_or_l1_block() => {
                        Err("sync status without a safe L2 head or an L1 block".into())
                    }
                    result => result,
                }
            })
            .await?;
        let safe_l2 = initial_derivation_status.safe_l2;
        let next_l2_timestamp = safe_l2.timestamp.saturating_add(rollup_config.block_time);
        // [MANTLE] The batcher emits only the post-Arsia blob format.
        if !rollup_config.is_mantle_arsia_active(next_l2_timestamp) {
            eyre::bail!(
                "Arsia is not active at the next L2 block ({next_l2_timestamp}): this batcher only \
                 emits the post-Arsia blob format"
            );
        }
        self.config.encoder_config.validate_for_rollup_config(&rollup_config, next_l2_timestamp)?;
        info!(safe_l2 = %safe_l2.number, "fetched safe L2 head");

        if self.config.metrics_enabled {
            let (layer, mut balance_rx) = BalanceMonitorLayer::new(
                signer_address,
                runtime.token().clone(),
                BalanceMonitorLayer::DEFAULT_POLL_INTERVAL,
            );
            // `layer()` spawns the polling task and moves cloned state into it.
            let _ = layer.layer(l1_provider.clone());
            let balance_cancellation = runtime.token().clone();
            let balance_handle = tokio::spawn(async move {
                loop {
                    tokio::select! {
                        biased;
                        () = balance_cancellation.cancelled() => break,
                        changed = balance_rx.changed() => {
                            if changed.is_err() {
                                break;
                            }
                            // Prometheus gauges are f64, so large U256 wei balances lose integer
                            // precision during conversion. This is acceptable for an ether gauge.
                            let balance_ether =
                                f64::from(*balance_rx.borrow_and_update()) / WEI_PER_ETHER;
                            BatcherMetrics::balance().set(balance_ether);
                        }
                    }
                }
            });
            background_tasks.push(("balance monitor relay", balance_handle.err_into().boxed()));
            info!(
                address = %signer_address,
                "batcher balance monitor started"
            );
        }

        let poller = RpcPollingSource::new(Arc::clone(&l2_provider));
        let source = PollingBlockSource::new(
            TokioRuntime::new(),
            poller,
            safe_l2,
            self.config.poll_interval,
        );
        let encoder =
            BatchEncoder::new(Arc::clone(&rollup_config), self.config.encoder_config.clone())?;

        let throttle = DaThrottle::new(self.config.throttle_controller());

        // Build the L1 head source: a hybrid of optional WS subscription + polling.
        let l1_head_stream =
            Self::build_l1_head_stream(self.config.l1_ws_url.as_ref(), self.config.network_timeout)
                .await;
        let l1_head_poller = RpcL1HeadPollingSource::new(Arc::new(l1_provider.clone()));
        let l1_head_source = HybridL1HeadSource::new(
            TokioRuntime::new(),
            l1_head_stream,
            l1_head_poller,
            self.config.poll_interval,
        );

        // Fetch L1 chain ID and construct the tx manager.
        let l1_chain_id =
            Self::rpc_retry("l1-chain-id", retry, rpc_timeout, || l1_provider.get_chain_id())
                .await?;
        let drain_timeout = self.config.resubmission_timeout * 2;
        // [MANTLE] The DA type `auto` price poller reads L1 on its own provider.
        let da_price_provider = l1_provider.clone();
        let tx_manager = SimpleTxManager::new(
            l1_provider,
            signer_config,
            tx_manager_config,
            l1_chain_id,
            Arc::new(BaseTxMetrics::new("batcher")),
        )
        .await
        .map_err(|e| eyre::eyre!("failed to create tx manager: {e}"))?;

        // A disabled throttle has nothing to push.
        if self.config.throttle.is_some() {
            background_tasks.extend(Self::spawn_throttle_pushers(
                std::slice::from_ref(&self.config.l2_eth_rpc_url),
                &throttle,
                &runtime,
                client_builder,
            )?);
        }

        let (derivation_status_tx, derivation_status_rx) = mpsc::channel(1);

        let derivation_status_handle = tokio::spawn(
            DerivationStatusPoller::new(
                rollup_node,
                self.config.poll_interval,
                initial_derivation_status,
                derivation_status_tx,
            )
            .run(runtime.clone()),
        );
        background_tasks
            .push(("derivation status poller", derivation_status_handle.err_into().boxed()));

        // [MANTLE] DA type `auto`: publish the cheaper DA type of each new L1 block. Otherwise
        // the preference stays `None` and the configured DA type is used.
        let (da_preference_tx, da_preference) = watch::channel(None);
        if self.config.da_auto {
            let encoder_config = &self.config.encoder_config;
            let size = DaSubmissionSize {
                calldata_bytes: encoder_config.calldata_frame_size() as u128 + 1,
                blobs: encoder_config.max_blobs_per_tx as u128,
            };
            let poller = DaPricePoller::new(
                da_price_provider,
                tx_manager.blob_fee_policy().clone(),
                size,
                self.config.min_tip_cap,
                self.config.min_basefee,
                self.config.poll_interval,
                da_preference_tx,
            );
            info!(?size, "DA type auto: choosing blobs or calldata from L1 prices");
            let handle = tokio::spawn(poller.run(runtime.clone()));
            background_tasks.push(("DA price poller", handle.err_into().boxed()));
        }

        // Build the driver.
        let (admin_handle, admin_rx) = AdminHandle::channel();
        let driver = BatchDriver::new(
            runtime,
            encoder,
            tx_manager,
            batcher_core::BatchDriverConfig {
                inbox: batch_inbox,
                max_pending_transactions: self.config.max_pending_transactions,
                drain_timeout,
                force_blobs_when_throttling: self.config.force_blobs_when_throttling,
                stopped: self.config.stopped,
            },
            throttle,
            BatchDriverInputs {
                source,
                l1_head_source,
                initial_l1_head,
                initial_derivation_status,
                derivation_status_rx,
                admin_rx,
                da_preference,
            },
        );

        // Without an admin server, drop the handle: the driver's admin arm then stays quiet.
        let admin_server = match self.config.admin_addr {
            Some(addr) => Some(AdminServer::spawn(addr, admin_handle).await?),
            None => {
                drop(admin_handle);
                None
            }
        };

        info!("batcher service components initialized");
        let cancellation = cancel_on_failure.disarm();
        Ok(ReadyBatcher { driver, admin_server, background_tasks, cancellation })
    }
}

#[cfg(test)]
mod tests {
    use std::{
        net::TcpListener,
        sync::atomic::{AtomicU8, Ordering},
    };

    use alloy_node_bindings::Anvil;
    use alloy_primitives::Address;
    use alloy_signer_local::PrivateKeySigner;
    use batcher_core::{ThrottleConfig, ThrottleController};
    use batcher_runtime::Cancellation;
    use batcher_tx_manager::SignerConfig;
    use httpmock::{Mock, prelude::*};
    use kona_genesis::{HardForkConfig, MantleHardForkConfig};
    use kona_protocol::{BlockInfo, L2BlockInfo, SyncStatus};
    use rstest::rstest;

    use super::*;
    use crate::test_utils::rpc_client_builder;

    /// The `SystemConfig` address of the mocked rollup config.
    const SYSTEM_CONFIG: Address = Address::repeat_byte(0x5c);

    /// The batch inbox of the mocked rollup config.
    const BATCH_INBOX: Address = Address::repeat_byte(0x1b);

    /// [MANTLE] A sync status with `current_l1` and `local_safe_l2`, every other field default.
    /// kona's `SyncStatus` has no `Default`, unlike Base's.
    fn sync_status(current_l1: BlockInfo, local_safe_l2: L2BlockInfo) -> SyncStatus {
        SyncStatus {
            current_l1,
            current_l1_finalized: BlockInfo::default(),
            head_l1: BlockInfo::default(),
            safe_l1: BlockInfo::default(),
            finalized_l1: BlockInfo::default(),
            unsafe_l2: L2BlockInfo::default(),
            safe_l2: L2BlockInfo::default(),
            finalized_l2: L2BlockInfo::default(),
            local_safe_l2,
        }
    }

    fn test_retry() -> RetryConfig {
        RetryConfig::unbounded(Duration::from_millis(1), Duration::from_millis(1))
    }

    /// Answers every JSON-RPC request whose body includes `request` with `result`, under id 0,
    /// the id of each client's first request.
    async fn mock_rpc<'a>(server: &'a MockServer, request: &str, result: String) -> Mock<'a> {
        let response = format!(r#"{{"jsonrpc":"2.0","id":0,"result":{result}}}"#);
        server
            .mock_async(|when, then| {
                when.method(POST).path("/").json_body_includes(request);
                then.status(200).header("content-type", "application/json").body(response);
            })
            .await
    }

    /// A local key, for the signer of [`mocked_config`] or the batcher a `SystemConfig`
    /// authorizes.
    fn key(byte: u8) -> PrivateKeySigner {
        PrivateKeySigner::from_slice(&[byte; 32]).unwrap()
    }

    /// A batcher whose L1 endpoint, execution client and rollup node are all `server`, signing
    /// with `signer`.
    ///
    /// [MANTLE] Base signed with a remote signer at `server` under any address; the batcher has
    /// no remote signer, so the address is the local key's.
    fn mocked_config(server: &MockServer, signer: &PrivateKeySigner) -> BatcherConfig {
        let url: Url = server.url("/").parse().unwrap();
        BatcherConfig {
            l1_rpc_url: url.clone(),
            l2_eth_rpc_url: url.clone(),
            rollup_rpc_url: url,
            signer: Some(SignerConfig::local(signer.clone())),
            poll_interval: Duration::from_millis(10),
            wait_node_sync_timeout: Duration::from_millis(200),
            ..BatcherConfig::default()
        }
    }

    /// [MANTLE] A rollup config of a Mantle chain with every fork at genesis, as on the
    /// proof-of-concept chain: `ecotone_time` set, so kona reads blobs, and Arsia active.
    fn mantle_rollup_config() -> RollupConfig {
        RollupConfig {
            batch_inbox_address: BATCH_INBOX,
            l1_system_config_address: SYSTEM_CONFIG,
            hardforks: HardForkConfig { ecotone_time: Some(0), ..HardForkConfig::default() },
            mantle_hardforks: MantleHardForkConfig {
                mantle_arsia_time: Some(0),
                ..MantleHardForkConfig::default()
            },
            ..RollupConfig::default()
        }
    }

    /// Serves [`mantle_rollup_config`], whose `SystemConfig` authorizes `authorized`, and returns
    /// the mock of the `batcherHash()` call.
    async fn mock_system_config(server: &MockServer, authorized: Address) -> Mock<'_> {
        mock_rollup_config_with(server, authorized, mantle_rollup_config()).await
    }

    /// Serves `rollup_config`, whose `SystemConfig` authorizes `authorized`, and returns the mock
    /// of the `batcherHash()` call.
    async fn mock_rollup_config_with(
        server: &MockServer,
        authorized: Address,
        rollup_config: RollupConfig,
    ) -> Mock<'_> {
        mock_rpc(
            server,
            r#"{"method":"optimism_rollupConfig"}"#,
            serde_json::to_string(&rollup_config).unwrap(),
        )
        .await;
        mock_rpc(server, r#"{"method":"eth_call"}"#, format!(r#""{}""#, authorized.into_word()))
            .await
    }

    /// A startup RPC read is retried until it succeeds.
    #[tokio::test]
    async fn rpc_retry_succeeds_after_transient_failure() {
        let attempts = AtomicU8::new(0);
        let value = BatcherService::rpc_retry("test", test_retry(), Duration::from_secs(1), || {
            let n = attempts.fetch_add(1, Ordering::SeqCst);
            async move { if n < 2 { Err("transient") } else { Ok(7u64) } }
        })
        .await
        .expect("retry should succeed after transient failures");
        assert_eq!(value, 7);
        assert_eq!(attempts.load(Ordering::SeqCst), 3);
    }

    /// A startup RPC read that keeps failing gives up at its timeout, naming the operation.
    #[tokio::test]
    async fn rpc_retry_times_out_while_failing() {
        let error = BatcherService::rpc_retry(
            "test-op",
            test_retry(),
            Duration::from_millis(20),
            || async { Err::<(), _>("always") },
        )
        .await
        .expect_err("retry should time out while the RPC keeps failing");
        assert_eq!(error.to_string(), "test-op timed out after 20ms");
    }

    /// Setup refuses a config the batcher cannot run before connecting to anything, and cancels
    /// its runtime.
    #[rstest]
    #[case::zero_poll_interval(
        BatcherConfig { poll_interval: Duration::ZERO, ..BatcherConfig::default() },
        "poll_interval must be greater than zero"
    )]
    #[case::zero_network_timeout(
        BatcherConfig { network_timeout: Duration::ZERO, ..BatcherConfig::default() },
        "network_timeout must be > 0, got 0s"
    )]
    #[case::zero_max_pending_transactions(
        BatcherConfig { max_pending_transactions: 0, ..BatcherConfig::default() },
        "max_pending_transactions must be greater than zero: the batcher would never submit a \
         transaction"
    )]
    #[case::stopped_without_admin_server(
        BatcherConfig { stopped: true, ..BatcherConfig::default() },
        "--stopped requires --admin-port: the batcher would start stopped with no way to start \
         it because the admin JSON-RPC server is not enabled"
    )]
    #[case::invalid_throttle(
        BatcherConfig {
            throttle: Some(ThrottleConfig { block_size_lower_limit: 0, ..ThrottleConfig::default() }),
            ..BatcherConfig::default()
        },
        "block_size_lower_limit must be greater than zero"
    )]
    #[case::recent_txs_depth_above_the_cap(
        BatcherConfig { check_recent_txs_depth: 129, wait_node_sync: true, ..BatcherConfig::default() },
        "check_recent_txs_depth 129 exceeds maximum of 128"
    )]
    #[case::no_signer(BatcherConfig::default(), "signer must be set before starting")]
    #[case::auto_without_a_calldata_frame_size(
        BatcherConfig { da_auto: true, ..BatcherConfig::default() },
        "DA type auto requires a calldata frame size (max_calldata_frame_size)"
    )]
    #[case::recent_txs_without_node_sync(
        BatcherConfig { check_recent_txs_depth: 1, ..BatcherConfig::default() },
        "check_recent_txs_depth requires wait_node_sync"
    )]
    #[tokio::test]
    async fn setup_refuses_a_config_it_cannot_run(
        #[case] config: BatcherConfig,
        #[case] expected: &str,
    ) {
        let runtime = TokioRuntime::new();

        let error = BatcherService::new(config).setup(runtime.clone()).await.unwrap_err();

        assert_eq!(error.to_string(), expected);
        assert!(runtime.is_cancelled());
    }

    /// Startup goes on once the rollup node has processed the L1 target, and gives up at the
    /// timeout while the node is behind it.
    #[rstest]
    #[case::reached(5, Ok(()))]
    #[case::behind(6, Err("wait_for_node_sync timed out"))]
    #[tokio::test]
    async fn wait_for_node_sync_waits_for_the_l1_target(
        #[case] target_l1: u64,
        #[case] expected: Result<(), &str>,
    ) {
        let server = MockServer::start_async().await;
        let status =
            sync_status(BlockInfo { number: 5, ..Default::default() }, L2BlockInfo::default());
        mock_rpc(
            &server,
            r#"{"method":"optimism_syncStatus"}"#,
            serde_json::to_string(&status).unwrap(),
        )
        .await;
        let rollup_node =
            RollupNode::new(&server.url("/").parse().unwrap(), rpc_client_builder()).unwrap();

        let result = BatcherService::wait_for_node_sync(
            &rollup_node,
            target_l1,
            Duration::from_millis(10),
            Duration::from_millis(100),
        )
        .await;

        assert_eq!(result.map_err(|error| error.to_string()), expected.map_err(String::from));
    }

    /// Setup refuses a signer the L1 `SystemConfig` does not authorize, since derivation would
    /// ignore its batches.
    #[tokio::test]
    async fn setup_rejects_a_signer_the_system_config_does_not_authorize() {
        let server = MockServer::start_async().await;
        let (signer, authorized) = (key(0x51), key(0xba).address());
        mock_system_config(&server, authorized).await;

        let error = BatcherService::new(mocked_config(&server, &signer))
            .setup(TokioRuntime::new())
            .await
            .expect_err("a batcher whose batches derivation ignores must not start");

        assert_eq!(
            error.to_string(),
            format!(
                "signer {signer} is not the batcher {batcher_hash} authorized by the L1 \
                 SystemConfig at {SYSTEM_CONFIG}",
                signer = signer.address(),
                batcher_hash = authorized.into_word(),
            )
        );
    }

    /// Setup reads the sync status again until it carries a safe head and an L1 block, instead of
    /// failing on the first answer without them.
    #[tokio::test]
    async fn setup_waits_for_a_sync_status_with_a_safe_head_and_an_l1_block() {
        let server = MockServer::start_async().await;
        let signer = key(0x51);
        mock_system_config(&server, signer.address()).await;
        mock_rpc(&server, r#"{"method":"eth_blockNumber"}"#, r#""0x1""#.into()).await;
        let status = |current_l1| {
            sync_status(
                BlockInfo { number: current_l1, ..Default::default() },
                L2BlockInfo {
                    block_info: BlockInfo { number: 5, ..Default::default() },
                    ..Default::default()
                },
            )
        };
        // The rollup node client numbers its requests, `optimism_rollupConfig` being 0, and
        // rejects an answer under another id, so its first two sync status reads are mocked as 1
        // and 2.
        let mut reads = Vec::new();
        for (id, status) in [(1, status(0)), (2, status(7))] {
            let response = format!(
                r#"{{"jsonrpc":"2.0","id":{id},"result":{}}}"#,
                serde_json::to_string(&status).unwrap()
            );
            let request = format!(r#"{{"method":"optimism_syncStatus","id":{id}}}"#);
            reads.push(
                server
                    .mock_async(|when, then| {
                        when.method(POST).path("/").json_body_includes(request);
                        then.status(200).header("content-type", "application/json").body(response);
                    })
                    .await,
            );
        }

        // Setup fails later, on the reads this test does not mock.
        let _ =
            BatcherService::new(mocked_config(&server, &signer)).setup(TokioRuntime::new()).await;

        for read in &reads {
            read.assert_calls_async(1).await;
        }
    }

    /// [MANTLE] Setup refuses a rollup config this batcher's batches would be lost under: one
    /// without `ecotone_time`, from which kona reads no blob, and one of a chain that is not
    /// Mantle.
    #[rstest]
    #[case::no_ecotone_time(
        RollupConfig { hardforks: HardForkConfig::default(), ..mantle_rollup_config() },
        "rollup config has no ecotone_time: kona-node would ignore blob batches; regenerate the \
         rollup config with AlignOpWithMantle"
    )]
    #[case::not_mantle(
        RollupConfig { mantle_hardforks: MantleHardForkConfig::default(), ..mantle_rollup_config() },
        "rollup config has no Mantle hardforks: refusing to run on a non-Mantle chain"
    )]
    #[tokio::test]
    async fn setup_refuses_a_rollup_config_kona_would_not_derive_its_batches_from(
        #[case] rollup_config: RollupConfig,
        #[case] expected: &str,
    ) {
        let server = MockServer::start_async().await;
        let signer = key(0x51);
        let batcher_hash = mock_rollup_config_with(&server, signer.address(), rollup_config).await;

        let error = BatcherService::new(mocked_config(&server, &signer))
            .setup(TokioRuntime::new())
            .await
            .expect_err("a batcher whose batches kona ignores must not start");

        assert_eq!(error.to_string(), expected);
        batcher_hash.assert_calls_async(0).await;
    }

    /// [MANTLE] Setup refuses to start below Arsia: the next L2 block would need the pre-Arsia
    /// format, which this batcher does not emit.
    #[tokio::test]
    async fn setup_refuses_to_start_before_arsia() {
        let server = MockServer::start_async().await;
        let signer = key(0x51);
        let rollup_config = RollupConfig {
            block_time: 2,
            mantle_hardforks: MantleHardForkConfig {
                mantle_arsia_time: Some(100),
                ..MantleHardForkConfig::default()
            },
            ..mantle_rollup_config()
        };
        mock_rollup_config_with(&server, signer.address(), rollup_config).await;
        mock_rpc(&server, r#"{"method":"eth_blockNumber"}"#, r#""0x1""#.into()).await;
        // The rollup node client numbers its requests, `optimism_rollupConfig` being 0.
        let status = sync_status(
            BlockInfo { number: 7, ..Default::default() },
            L2BlockInfo {
                block_info: BlockInfo { number: 5, timestamp: 96, ..Default::default() },
                ..Default::default()
            },
        );
        let response = format!(
            r#"{{"jsonrpc":"2.0","id":1,"result":{}}}"#,
            serde_json::to_string(&status).unwrap()
        );
        server
            .mock_async(|when, then| {
                when.method(POST)
                    .path("/")
                    .json_body_includes(r#"{"method":"optimism_syncStatus"}"#);
                then.status(200).header("content-type", "application/json").body(response);
            })
            .await;

        let error = BatcherService::new(mocked_config(&server, &signer))
            .setup(TokioRuntime::new())
            .await
            .expect_err("a batcher below Arsia must not start");

        assert_eq!(
            error.to_string(),
            "Arsia is not active at the next L2 block (98): this batcher only emits the post-Arsia \
             blob format"
        );
    }

    /// The DA limits are pushed to every sequencer, and the pushers stop when the runtime is
    /// cancelled.
    #[tokio::test]
    async fn spawn_throttle_pushers_pushes_the_da_limits_to_every_sequencer() {
        let (first, second) = (MockServer::start_async().await, MockServer::start_async().await);
        let pushes = [
            mock_rpc(&first, r#"{"method":"miner_setMaxDASize"}"#, "true".into()).await,
            mock_rpc(&second, r#"{"method":"miner_setMaxDASize"}"#, "true".into()).await,
        ];
        let sequencer_urls = [first.url("/").parse().unwrap(), second.url("/").parse().unwrap()];
        let throttle = DaThrottle::new(ThrottleController::disabled());
        let runtime = TokioRuntime::new();

        let pushers = BatcherService::spawn_throttle_pushers(
            &sequencer_urls,
            &throttle,
            &runtime,
            rpc_client_builder(),
        )
        .unwrap();

        tokio::time::timeout(Duration::from_secs(5), async {
            for push in &pushes {
                while push.calls_async().await == 0 {
                    tokio::task::yield_now().await;
                }
            }
        })
        .await
        .expect("both sequencers must be pushed the limits");
        runtime.cancel();
        for (_, pusher) in pushers {
            tokio::time::timeout(Duration::from_secs(5), pusher)
                .await
                .expect("the pusher must stop on cancellation")
                .unwrap();
        }
    }

    /// The L1 head stream keeps its `WebSocket` provider alive after the builder returns, so new L1
    /// heads keep arriving.
    #[tokio::test]
    async fn l1_head_stream_outlives_its_builder() {
        let anvil = Anvil::new().spawn();
        let mut heads = BatcherService::build_l1_head_stream(
            Some(&anvil.ws_endpoint_url()),
            BatcherConfig::default().network_timeout,
        )
        .await;

        // The builder has returned, so the stream alone must keep the WS provider alive.
        let miner = RootProvider::<Ethereum>::new_http(anvil.endpoint_url());
        for expected in 1..=2 {
            miner.raw_request::<(), String>("evm_mine".into(), ()).await.unwrap();
            let head = tokio::time::timeout(Duration::from_secs(5), heads.next()).await;
            assert_eq!(head.unwrap(), Some(expected));
        }
    }

    /// An L1 WS endpoint that accepts the connection but never completes the handshake does not
    /// hold the startup. Once the network timeout elapses the batcher falls back to polling.
    #[tokio::test(start_paused = true)]
    async fn l1_head_stream_falls_back_to_polling_when_the_ws_endpoint_never_answers() {
        let silent = TcpListener::bind("127.0.0.1:0").unwrap();
        let silent_url = format!("ws://{}", silent.local_addr().unwrap()).parse().unwrap();
        let network_timeout = Duration::from_secs(10);
        let started = tokio::time::Instant::now();

        let _heads = tokio::time::timeout(
            network_timeout * 2,
            BatcherService::build_l1_head_stream(Some(&silent_url), network_timeout),
        )
        .await
        .expect("the build must give up instead of hanging");

        // The fallback came from the timeout, not from a fast error.
        assert!(started.elapsed() >= network_timeout);
    }
}
