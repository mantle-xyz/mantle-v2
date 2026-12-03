//! Mantle batch submitter.
//!
//! [MANTLE] Base runs the batcher as the `base batcher` subcommand of its node binary, through
//! `base-cli-utils` (`RuntimeManager::run_until_shutdown`, `crates/utilities/cli/src/runtime.rs`,
//! and the metrics and logging setup of `bin/base/src/cli.rs`). This is the minimal equivalent:
//! a tokio runtime, a cancellation token tripped by SIGINT or SIGTERM, and an optional
//! Prometheus listener with the batcher's histogram buckets.

use std::net::SocketAddr;

use batcher_cli::{BatcherArgs, configure_prometheus};
use clap::Parser;
use metrics_exporter_prometheus::PrometheusBuilder;
use tokio::signal::unix::{SignalKind, signal};
use tokio_util::sync::CancellationToken;
use tracing_subscriber::EnvFilter;

/// Posts the sequencer's L2 blocks to L1 as singular batches. The L1 signer is configured by
/// environment variables (`PRIVATE_KEY`, or a GCP or AWS KMS key): see the `batcher-cli` README.
#[derive(Parser, Debug)]
#[command(name = "batcher", version)]
struct Cli {
    #[command(flatten)]
    batcher: BatcherArgs,

    /// Serve Prometheus metrics on this address; metrics are off when unset.
    #[arg(long = "metrics-addr", env = "BATCHER_METRICS_ADDR")]
    metrics_addr: Option<SocketAddr>,
}

fn main() -> eyre::Result<()> {
    tracing_subscriber::fmt()
        .with_env_filter(EnvFilter::try_from_default_env().unwrap_or_else(|_| "info".into()))
        .init();
    let cli = Cli::parse();
    let runtime = tokio::runtime::Builder::new_multi_thread().enable_all().build()?;
    runtime.block_on(async move {
        let metrics_enabled = cli.metrics_addr.is_some();
        if let Some(addr) = cli.metrics_addr {
            configure_prometheus(PrometheusBuilder::new().with_http_listener(addr))?.install()?;
        }

        let cancel = CancellationToken::new();
        let on_signal = cancel.clone();
        let mut terminate = signal(SignalKind::terminate())?;
        let signals = tokio::spawn(async move {
            tokio::select! {
                _ = tokio::signal::ctrl_c() => {}
                _ = terminate.recv() => {}
            }
            on_signal.cancel();
        });

        // Boxed: the batcher's future nests deeply enough to overflow the compiler's layout
        // query depth when held inline in this block.
        let result = Box::pin(cli.batcher.exec(metrics_enabled, cancel.clone())).await;
        cancel.cancel();
        signals.abort();
        result
    })
}
