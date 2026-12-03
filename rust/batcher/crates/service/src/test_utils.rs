//! The RPC client builder the tests share.
//!
//! [MANTLE] Base's fake sequencer for the leader search is removed with the multi-sequencer
//! support it tested.

use crate::{BatcherConfig, RpcClientBuilder};

/// A builder of clients with the network timeout of [`BatcherConfig::default`].
pub fn rpc_client_builder() -> RpcClientBuilder {
    RpcClientBuilder::new(BatcherConfig::default().network_timeout)
}
