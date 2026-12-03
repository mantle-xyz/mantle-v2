#![doc = include_str!("../README.md")]
#![doc(
    html_logo_url = "https://avatars.githubusercontent.com/u/16627100?s=200&v=4",
    html_favicon_url = "https://avatars.githubusercontent.com/u/16627100?s=200&v=4",
    issue_tracker_base_url = "https://github.com/base/base/issues/"
)]
#![cfg_attr(docsrs, feature(doc_cfg, doc_auto_cfg))]
#![cfg_attr(not(test), warn(unused_crate_dependencies))]

mod error;
pub use error::SourceError;

mod event;
pub use event::L2BlockEvent;

mod traits;
pub use traits::UnsafeBlockSource;

mod polling;
pub use polling::{PollingBlockSource, PollingSource};

mod l1_source;
pub use l1_source::L1HeadSource;

mod l1_polling;
pub use l1_polling::L1HeadPolling;

mod l1_hybrid;
pub use l1_hybrid::HybridL1HeadSource;

#[cfg(any(test, feature = "test-utils"))]
pub mod test_utils;

/// An L2 block whose transactions are the raw EIP-2718 bytes the execution client returned.
///
/// [MANTLE] Raw bytes keep the batcher independent of transaction types: a batch carries
/// transactions opaquely, so a new type (e.g. EIP-8430 `0x79`) needs no batcher change. Base uses a
/// typed `L2Block` here.
pub type L2Block = alloy_consensus::Block<alloy_primitives::Bytes>;

/// The EIP-2718 type byte of a deposit transaction.
pub const DEPOSIT_TX_TYPE: u8 = 0x7E;

/// Whether a raw EIP-2718 transaction is a deposit.
pub fn is_deposit(tx: &[u8]) -> bool {
    tx.first() == Some(&DEPOSIT_TX_TYPE)
}

#[cfg(test)]
mod l2_block_tests {
    use super::*;

    #[test]
    fn deposit_detection_uses_the_type_byte() {
        assert!(is_deposit(&[0x7E, 0x01]));
        assert!(!is_deposit(&[0x02, 0x7E]));
        assert!(!is_deposit(&[]));
    }
}
