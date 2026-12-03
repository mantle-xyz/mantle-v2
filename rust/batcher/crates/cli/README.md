# `batcher-cli`

Arguments and startup for the `batcher` binary, ported from Base's `base batcher`
subcommand (base/base @ 6b0d9daef). Every flag has a `BATCHER_`-prefixed environment
variable.

## Endpoints

- `--l1-rpc-url` / `BATCHER_L1_ETH_RPC`: L1 HTTP RPC. `--l1-ws-url` optionally adds a
  new-heads subscription alongside polling.
- `--l2-eth-rpc` / `BATCHER_L2_ETH_RPC`: the sequencer's execution client (reth). It must
  expose the `debug` namespace: L2 blocks are read with `debug_getRawBlock`, as raw bytes, so
  a transaction type the batcher does not know is batched unchanged. Unless `--no-throttle`
  is set, the DA limits are pushed to it with `miner_setMaxDASize`; an endpoint that answers
  method not found stops the batcher.
- `--rollup-rpc` / `BATCHER_ROLLUP_RPC`: the sequencer's kona-node. The batcher reads the
  rollup config (`optimism_rollupConfig`), posts to its `batch_inbox_address`, and follows
  derivation through `optimism_syncStatus`.

Mantle runs one sequencer, so Base's sequencer list, leader tracking and shadow mode are
removed.

## Signer

The L1 signer is configured by environment variables, not flags, with the rules of the
op-succinct proposer: exactly one of GCP KMS (`HSM_API_NAME` + `HSM_CREDENTIALS`, or the
`GOOGLE_*` keyring variables), AWS KMS (`L1_SIGNER_AWS_KMS_KEY_ID`, with `AWS_REGION` unless
the key id is an ARN) or `PRIVATE_KEY`. A KMS key signs a probe digest at startup. The
batcher refuses to start unless the signer is the `SystemConfig` batcher, since derivation
would ignore every batch it posts.

## Data availability

`--data-availability-type` selects `blobs` (default) or `calldata`. Blob frames fill a
blob; calldata transactions carry at most `--max-calldata-size-bytes` (default 120000, the
Go batcher's `--max-l1-tx-size-bytes`). For calldata configurations, throttling forces
blobs unless `--no-force-blobs-when-throttling` is set.

Blob transactions are priced from a `max_priority_fee_per_gas` per blob carried from one
blob transaction to the next, between `--max-priority-fee-per-gas-per-blob-lower-bound`
(default 0.01 gwei) and `--max-priority-fee-per-gas-per-blob-upper-bound` (default 10 gwei),
decaying to `--max-priority-fee-per-gas-per-blob-decay-percent` (default 90) of what a
landed one paid; the `batcher-tx-manager` README describes this policy. `--min-tip-cap` and
`--min-basefee` floor the fees of calldata transactions.

## Channels and throttling

`--max-channel-duration` (default 10 L1 blocks) and `--sub-safety-margin` (default 2) bound a
channel's lifetime, `--compressed-size-target` optionally closes it earlier, and
`--brotli-quality` sets Brotli `0..=11` (default 9). The defaults of `--poll-interval` (2s),
`--max-channel-duration` and `--sub-safety-margin` are those of the Go batcher's deployment.

`--throttle-start-threshold` and `--throttle-full-threshold` set the DA backlog from which the
batcher throttles, and throttles the most; `--throttle-strategy` (`off`, `step`, `linear`,
`quadratic`) how the intensity grows between them, and the `--throttle-*-limit` flags the DA
limits pushed at either end. `--no-throttle` disables throttling.

## Operations

`--admin-port` (with `--admin-addr`) serves the admin JSON-RPC API; `--stopped` starts
without submitting until `admin_startBatcher`. `--wait-node-sync` waits at startup until the
rollup node has processed the L1 head (or, with `--check-recent-txs-depth`, the block of the
batcher's latest transaction), up to `--wait-node-sync-timeout`.
