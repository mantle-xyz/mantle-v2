//! Events emitted by an [`UnsafeBlockSource`][crate::UnsafeBlockSource].

use crate::L2Block;

/// Events emitted by an [`UnsafeBlockSource`][crate::UnsafeBlockSource].
#[derive(Debug, Clone)]
pub enum L2BlockEvent {
    /// A new unsafe L2 block arrived.
    Block(Box<L2Block>),
    /// An L2 reorg was detected.
    Reorg,
}
