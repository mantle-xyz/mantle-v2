# op-revm-block-replay

Replays historical Mantle blocks through this workspace's `op-revm`, or with
`ENGINE=op-evm2` through `op-evm2`'s block executor (the one op-reth runs), and compares
the result against an archive node, so a change to the EVM is checked against the chain
and not only against unit tests.

## What it checks, per block

| Layer | Fields |
|---|---|
| receipt | `status`, `gasUsed`, `cumulativeGasUsed`, `logs` (byte-wise, ordered), `logsBloom`, `depositNonce` |
| block | `receiptsRoot` against the header; with `op-evm2` also `blobGasUsed` (the DA footprint) |
| post-state | `balance` / `nonce` / `code_hash` of every touched account, and every touched storage slot (`STATE_VERIFY=true`) |

A failing gas comparison also prints the three terms behind `tx_gas_used` and the inputs
to intrinsic gas, so a mismatch says which term diverged, not just which transaction.

With `op-evm2`, a block that mismatches is replayed once more, step by step against the
node's `debug_traceTransaction`, until a transaction differs. The output then ends with the
first step that starts differently: elsewhere in the code, with other gas or on another
stack. The step before it is the one that ran differently, and both are printed. If every
step is alike the output says so: the difference is then in the intrinsic gas, the refund,
the fees or the deposit rules. A block that matches is not traced, so a range that matches
pays nothing for this.

Both engines start each block from the same RPC-backed parent state and go through the
same checks. `op-revm` writes the EIP-4788 / EIP-2935 slots itself; `op-evm2`'s executor
makes those system calls. With `op-evm2` the receipt fields come from the receipts the
executor built, and `receiptsRoot` is recomputed from them with Mantle's deposit fields
stripped, as op-reth does.

A state value the node cannot return makes the block an `ERROR`: an unread value is
unverified, not a match.

## Running

```bash
cd rust/op-revm/examples/block-replay
cp .env.example .env          # every knob, and which value to pick, is documented there
cargo run --release -p op-revm-block-replay
```

Environment variables override `.env`, which is how shards are launched:

```bash
MANTLE_URL=http://archive:8545 START_BLOCK=94355444 END_BLOCK=94365443 \
STATE_VERIFY=true PROGRESS_FILE=/tmp/p.txt \
  cargo run --release -p op-revm-block-replay
```

The public endpoints serve everything the replay reads, which makes a quick op-evm2 check
of a few Arsia-era blocks a one-liner:

```bash
MANTLE_URL=https://rpc.mantle.xyz ENGINE=op-evm2 START_BLOCK=94355444 END_BLOCK=94355453 \
STATE_VERIFY=true PROGRESS_FILE=/tmp/p.txt \
  cargo run --release -p op-revm-block-replay
```

## Reading the output

The first line states what this process was told to do — chain, endpoint, engine, fork
mode, range, how much is already done, and the progress file. Progress is then reported
every 100 blocks with a rate and an ETA.

A matching block prints nothing. A mismatching block prints its full per-transaction
detail, so anything on stdout other than a progress line is a finding. A state mismatch
with `STATE_VERIFY=true` fails the block too, even when every receipt matches. The run
ends with either `ALL BLOCKS MATCH` or `MISMATCH ... at N / M block(s)` and the block
numbers.

`PROGRESS_FILE` gets one `<block> OK|MISMATCH|ERROR <engine>` line per block, flushed as it
goes. Rerunning the same range with the same file and engine skips the blocks already listed,
so an interrupted run resumes rather than restarts; another engine's lines do not count, so
the same file can serve both engines. `ERROR` is a block that could not be
replayed, usually because the node failed to answer; the range continues, but a shard
gives up after enough consecutive failures rather than marking the rest ERROR.

## Longer ranges

Split the range across separate processes rather than raising `CONCURRENCY`. Each needs a
disjoint range and **its own** `PROGRESS_FILE`; sharing one corrupts both, since the file
is only read at startup and appended to without coordination between processes.

The reference node is the limit, not this tool. Watch its CPU and memory and add shards
gradually.

Public endpoints rate-limit (HTTP 429) and serve historical state slowly, at seconds to
minutes per block. Beyond a spot check, point `MANTLE_URL` at an archive node without a rate
limit, such as an internal one. They do not serve `debug_traceTransaction` either, so there
a mismatch names the transaction but not the step.

To replay a chain's whole history after an op-evm2 change, run op-reth's `re-execute` on an
archive datadir instead: it reads state from the database, checks every state change against
the changesets, and covers millions of blocks in minutes. This tool then names the
transaction and the step on the blocks that `re-execute` flags.

## Out of scope

Blocks below the Skadi activation. Mantle's earlier ladder (MantleBaseFee → Everest →
Euboea) is not modelled, so those blocks fall back to Bedrock and mismatch by design.

With `ENGINE=op-evm2`, blocks below the Arsia activation, and chains other than 5000 and
5003. op-evm2 implements no Mantle fork before Arsia, so such a block is an `ERROR`
rather than a mismatch.
