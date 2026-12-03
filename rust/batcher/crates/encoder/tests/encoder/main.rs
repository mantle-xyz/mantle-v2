//! Integration tests of the batcher encoder through its public API, one module per subject.

pub mod common;

mod auto_da;
mod backlog;
mod channels;
mod go_cross;
mod ingest;
mod lease;
mod packing;
mod reconcile;
mod replay;
mod roundtrip;
