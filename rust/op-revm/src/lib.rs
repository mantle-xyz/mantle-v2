//! Optimism-specific constants, types, and helpers.
#![cfg_attr(not(test), warn(unused_crate_dependencies))]
#![cfg_attr(not(feature = "std"), no_std)]

#[cfg(not(feature = "std"))]
extern crate alloc as std;

pub mod api;
pub mod constants;
pub mod evm;
pub mod fast_lz;
pub mod handler;
pub mod l1block;
pub mod precompiles;
pub mod result;
pub mod spec;
pub mod transaction;

#[cfg(test)]
mod catch_error_tests;

pub use revm;

pub use api::{
    builder::OpBuilder,
    default_ctx::{DefaultOp, OpContext},
};
// [MANTLE] Expose the native execution mode to the node and proof consumers.
pub use evm::{Eip8430ExecutionMode, OpEvm};
pub use l1block::L1BlockInfo;
pub use result::OpHaltReason;
pub use spec::*;
pub use transaction::{
    OpTransaction, bvm_eth::*, error::OpTransactionError, estimate_tx_compressed_size,
};
