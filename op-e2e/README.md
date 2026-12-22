# `op-e2e`

Issues: [monorepo](https://github.com/ethereum-optimism/optimism/issues?q=is%3Aissue%20state%3Aopen%20label%3AA-op-e2e)

Pull requests: [monorepo](https://github.com/ethereum-optimism/optimism/pulls?q=is%3Aopen+is%3Apr+label%3AA-op-e2e)

Design docs:
- [test infra draft design-doc]: active discussion of end-to-end testing approach

[test infra draft design-doc](https://github.com/ethereum-optimism/design-docs/pull/165)

`op-e2e` is a collection of Go integration tests.
It is named `e2e` after end-to-end testing,
for those tests where we integration-test the full system, rather than only specific services.


## Quickstart

```bash
make test-actions
make test-ws
```

## Overview

`op-e2e` can be categorized as following:
- `op-e2e/actions/`: imperative test style, more DSL-like, with a focus on the state-transition parts of services.
  Parallel processing is actively avoided, and a mock clock is used.
  - `op-e2e/actions/*`: sub-packages categorize specific domains to test.
  - `op-e2e/actions/mantletests/proofs` covers Mantle state transitions and Kona proofs.
- `op-e2e/system`: integration tests with a L1 miner and a L2 with sequencer, verifier, batcher and proposer.
  These tests do run each service almost fully, including parallel background jobs and real system clock.
  These tests focus less on the onchain state-transition aspects, and more on the offchain integration aspects.
- [Engine API tests](#mantle-reth) check Mantle deposits, precompiles and Arsia fees on a full node.

System tests use Mantle Reth for L2. Set `OP_RETH_EXEC_PATH` or put `op-reth` on your PATH.
For multi-chain interop coverage, see [the acceptance tests](../op-acceptance-tests/tests/interop/).

### Generating Binding

Bindings for a contract can be generated (or updated) using

```
make gen-binding CONTRACT=OPContractsManager
```


### `action`-tests

Action tests are set up in a compositional way:
each service is instantiated as actor, and tests can choose to run just the relevant set of actors.
E.g. a test about data-availability can instantiate the batcher, but omit the proposer.

One action, across all services, runs at a time.
No live background processing or system clock affects the actors:
this enables individual actions to be deterministic and reproducible.

With this synchronous processing, action-test can reliably navigate towards
these otherwise hard-to-reach edge-cases, and ensure the state-transition of service,
and the interactions between this state, are covered.

Action-tests do not cover background processes or peripherals.
E.g. P2P, CLI usage, and dynamic block building are not covered.

### `system`-tests

> [!IMPORTANT]
> System tests are deprecated. While existing tests should continue to be maintained,
> any net-new tests should be added in [op-acceptance-tests](../op-acceptance-tests/) instead.

System tests are more complete than `action` tests, but also require a live system.
This trade-off enables coverage of most of each Go service,
at the cost of making navigation to cover the known edge-cases less reliable and reproducible.
This test-type is thus used primarily for testing of the offchain service aspects.

By running a more full system, test-runners also run into resource-limits more quickly.
This may result in lag or even stalled services.
Improvements, as described in the [test infra draft design-doc],
are in active development, to make test execution more reliable.

### Mantle Reth

Set `OP_RETH_EXEC_PATH` or put `op-reth` on PATH. Run `go test ./e2eutils/engineapi/test`
from this directory to exercise Limb and Arsia with isolated nodes and fixed transaction lists.

Each L2 action engine starts a private node with a temporary database. The action
client selects transactions by sender and nonce, disables automatic pool inclusion,
and requests a payload with the exact list. Queries for remaining gas use the
executed payload. Adding a transaction invalidates the cached result. Actions can
inspect receipts after sealing, but cannot read an intermediate state.

The action client checks signatures and the returned transaction list to model
synchronous rejection of invalid derived batches. A real node may instead fail
asynchronously or omit a transaction. A missing payload ID alone does not prove
that a batch is invalid. Use the unwrapped Engine RPC tests to check node behavior.

Run the following from `op-e2e` with `OP_RETH_EXEC_PATH` set. The verifier in
`TestMantleRethInvalidBatch` sends derived attributes directly to Reth. On Arsia,
the replacement block must drop **all** user transactions, and the next valid
block must become safe. Both cases fail on `mantle-v1.7.0`. A bad signature stalls
the safe head, and an insufficient balance leaves the other user transaction in
the block. Run this check explicitly when qualifying a Reth build.

```sh
OP_E2E_RETH_INVALID_BATCH=true go test -count=1 -run '^TestMantleRethInvalidBatch$' ./actions/mantletests/proofs
```

Set `KONA_HOST_PATH` to the absolute path of `kona-host` to run the native proof
tests. `TestMantleKonaChildClaim` submits block 1 to L1 and checks the derived
output root. The negative case flips one bit and verifies the block number,
claimed root and computed root in the host's rejection log.

```sh
go test -count=1 -run '^TestMantleKona(Genesis|Child)Claim$' ./actions/mantletests/proofs
```

`TestMantleRethEngineAPI` runs the Engine RPC cases and checks two Reth-specific
failure modes. A bad block hash returns `INVALID` from `newPayload`. A required deposit
above the block gas limit starts an asynchronous build, then `getPayload` returns
`-38001`. Lowering the gas on the same deposit allows the block to be imported.

A separate check on Mantle Reth `mantle-v1.7.0` found that a block gas limit of
`2^63` passed `newPayload` on both forks. The action fixture rejects this limit
at forkchoice update. Keep its rejection test until the execution team confirms
the expected limit and validation stage.

`TestMantleRethActionGenesis` checks deposits, precompiles and state proofs.
On Arsia it also checks the deployed GasPriceOracle against the Go fee calculation.
Run `go test ../op-core/fees` for the FastLZ and Fjord vectors. With cgo enabled,
the same compression vectors also run against the C reference implementation.

## Product

### Optimization target

Historically `op-e2e` has been optimized for test-coverage of the Go OP-Stack.
This is changing with the advance of alternative OP-Stack client implementations.

New test framework improvements should optimize for multi-client testing.

### Vision

Generally, design-discussion and feedback from active test users converges on:
- a need to share test-resources, to host more tests while reducing overhead.
- a need for a DSL, to better express common test constructs.
- less involved test pre-requisites: the environment should be light and simple, welcoming new contributors.
  E.g. no undocumented one-off makefile prerequisites.

## Design principles

- Interfaces first. We should not hardcode test-utilities against any specific client implementation,
  this makes a test less parameterizable and less cross-client portable.
- Abstract setup to make it the default to reduce resource usage.
  E.g. RPC transports can run in-process, and avoid websocket or HTTP costs,
  and ideally the test-writer does not have to think about the difference.
- Avoid one-off test chain-configurations. Tests with more realistic parameters are more comparable to production,
  and easier consolidated onto shared testing resources.
- Write helpers and DSL utilities, avoid re-implementing common testing steps.
  The better the test environment, the more inviting it is for someone new to help improve test coverage.
- Use the right test-type. Do not spawn a full system for something of very limited scope,
  e.g. when it fits better in a unit-test.
