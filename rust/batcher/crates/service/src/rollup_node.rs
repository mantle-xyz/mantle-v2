//! The rollup node whose derivation the batcher follows.
//!
//! [MANTLE] Rewritten. Base followed the rollup node of the leader among several sequencers, or a
//! parity validator in shadow mode. Mantle runs one sequencer, so the batcher reads one kona-node,
//! with kona's own types so the JSON shape is the one kona-node serves.

use batcher_core::DerivationStatus;
use jsonrpsee::{http_client::HttpClient, proc_macros::rpc};
use kona_genesis::RollupConfig;
use kona_protocol::SyncStatus;
use url::Url;

use crate::{DerivationStatusProvider, RpcClientBuilder};

/// The `optimism_*` methods the batcher calls (kona `crates/node/rpc/src/jsonrpsee.rs`).
#[rpc(client, namespace = "optimism")]
pub trait RollupNodeApi {
    /// Current sync status.
    #[method(name = "syncStatus")]
    async fn sync_status(&self) -> jsonrpsee::core::RpcResult<SyncStatus>;

    /// Rollup config, including Mantle fork times.
    #[method(name = "rollupConfig")]
    async fn rollup_config(&self) -> jsonrpsee::core::RpcResult<RollupConfig>;
}

/// The kona-node whose rollup config the batcher reads and whose derivation it follows.
#[derive(Debug)]
pub struct RollupNode {
    client: HttpClient,
}

impl RollupNode {
    /// Connects to the rollup node at `url`.
    ///
    /// # Errors
    ///
    /// Returns an error when `url` is not an HTTP URL.
    pub fn new(url: &Url, client_builder: RpcClientBuilder) -> eyre::Result<Self> {
        Ok(Self { client: client_builder.client(url)? })
    }

    /// The JSON-RPC client of the rollup node.
    pub const fn client(&self) -> &HttpClient {
        &self.client
    }
}

/// Reads the derivation status from the rollup node's `optimism_syncStatus`, using
/// `local_safe_l2` like the Go batcher (`op-batcher/batcher/sync_actions.go`) and Base.
impl DerivationStatusProvider for RollupNode {
    async fn derivation_status(
        &self,
    ) -> Result<DerivationStatus, Box<dyn std::error::Error + Send + Sync>> {
        let status = self.client.sync_status().await?;
        Ok(DerivationStatus {
            safe_l2: status.local_safe_l2.block_info,
            current_l1: status.current_l1,
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Reads the rollup config and the derivation status from a live rollup node: kona-node, or
    /// a Go op-node, whose JSON these kona types also read. Run with
    /// `MANTLE_ROLLUP_RPC=<url> cargo test -p batcher-service --lib -- --ignored live_rollup`.
    #[tokio::test]
    #[ignore = "needs a live rollup node"]
    async fn live_rollup_node_serves_the_config_and_the_derivation_status() {
        let url: Url = std::env::var("MANTLE_ROLLUP_RPC").unwrap().parse().unwrap();
        let node = RollupNode::new(&url, crate::test_utils::rpc_client_builder()).unwrap();

        let config = node.client().rollup_config().await.unwrap();
        assert!(config.is_mantle(), "a Mantle rollup config");
        let status = node.derivation_status().await.unwrap();
        assert!(status.safe_l2.number > 0, "a safe L2 head");
        assert!(status.current_l1.number > 0, "an L1 block being derived");
    }
}
