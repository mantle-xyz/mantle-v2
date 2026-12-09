# batcher

Rust batch submitter for Mantle, ported from base/base @ 6b0d9daef (MIT, crates/batcher/*,
crates/utilities/{runtime,metrics,retry,balance-monitor,tx-manager}, crates/common/blobs) and
mantle-xyz/op-succinct @ e6162b28 (utils/signer).

The port started from base/base @ 8e4fc3578; runtime, metrics, retry, balance-monitor, blobs,
comp and source are identical at 6b0d9daef, and encoder took Base's 8e4fc3578..6b0d9daef diff
(#6535, per-channel artifact confirmation counts) as a patch.

`rust/MANTLE_CHANGES.md` §3.15 is the registry of this port: renames, the Base types replaced by
Mantle's, every Mantle change (marked `[MANTLE]` in the code), and how to run the cross-checks
against the Go stack.

Porting rules:
1. Base files are copied and renamed with `rename.sh`; beyond that, only Base-private types are
   replaced by Mantle's (kona, op-alloy) and Mantle changes are marked `[MANTLE]`.
2. L2 blocks are `alloy_consensus::Block<Bytes>`: transactions stay raw EIP-2718 bytes, so a new
   transaction type needs no batcher change. Only the first (L1-info deposit) is decoded.
   Blocks are read with `debug_getRawBlock` (reth and op-geth), so the execution client must
   expose the `debug` namespace to the batcher.
3. Output: singular batches, Brotli, posted as blobs (default), calldata, or `auto` (blobs or
   calldata per submission from L1 prices, as Go op-batcher's). No span batches, no zlib.

Removed from Base: multi-sequencer leader tracking (sequencers.rs), shadow mode and the L2 block
parity monitor (l2_block_parity.rs), the remote (op-signer) signer.

Layout: `crates/*` (libraries), `bin/batcher` (the binary), `tools/gen-vectors` (Go reference
data and Go-side derivation for the cross-checks).
