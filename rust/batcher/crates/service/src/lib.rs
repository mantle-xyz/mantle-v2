#![doc = include_str!("../README.md")]
#![doc(
    html_logo_url = "https://avatars.githubusercontent.com/u/16627100?s=200&v=4",
    html_favicon_url = "https://avatars.githubusercontent.com/u/16627100?s=200&v=4",
    issue_tracker_base_url = "https://github.com/base/base/issues/"
)]
#![cfg_attr(docsrs, feature(doc_cfg, doc_auto_cfg))]
#![cfg_attr(not(test), warn(unused_crate_dependencies))]

mod config;
pub use config::BatcherConfig;

mod recent_txs;
pub use recent_txs::{MAX_CHECK_RECENT_TXS_DEPTH, RecentTxSyncTarget};

mod system_config;
pub use system_config::{ISystemConfig, SystemConfigBatcher};

mod source;
pub use source::RpcPollingSource;

mod l1_source;
pub use l1_source::RpcL1HeadPollingSource;

mod throttle;
pub use throttle::ThrottlePusher;

mod da_price;
pub use da_price::DaPricePoller;

mod derivation_status_poller;
pub use derivation_status_poller::{DerivationStatusPoller, DerivationStatusProvider};

mod rpc_client_builder;
pub use rpc_client_builder::RpcClientBuilder;

mod rollup_node;
pub use rollup_node::{RollupNode, RollupNodeApiClient};

mod service;
pub use service::{BackgroundTask, BatcherService, ReadyBatcher, ServiceDriver};

#[cfg(test)]
pub mod test_utils;
