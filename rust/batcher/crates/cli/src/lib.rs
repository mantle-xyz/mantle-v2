#![doc = include_str!("../README.md")]

mod cli;
pub use cli::{BatcherArgs, DaTypeArg};

mod metrics;
pub use metrics::configure_prometheus;
