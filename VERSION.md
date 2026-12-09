# Mantle Core Component Versions

## Current Versions

Current round: **`mantle-v1.7`** (no network upgrade, so no code name)

| Component | Version          | Released | Previous version |
|---|------------------|---|------------------|
| op-geth | [`v1.6.4`](https://github.com/mantlenetworkio/op-geth/releases/tag/v1.6.4) | 2026-11-06 | — |
| mantle-v2 | [`v1.7.0`](https://github.com/mantle-xyz/mantle-v2/releases/tag/v1.7.0) | 2026-12-09 | — |
| reth | [`mantle-v1.7.0`](https://github.com/mantle-xyz/reth/releases/tag/mantle-v1.7.0) | 2026-12-09 | — |
| op-succinct | [`mantle-v1.7.0`](https://github.com/mantle-xyz/op-succinct/releases/tag/mantle-v1.7.0) | 2026-12-09 | — |
| mantle-da-indexer | `v1.6.3`         | — | —                |
| lithosphere | `mantle-v1.6.3`  | — | —                |

`—` means the component has not yet adopted unified numbering; **Previous version** is its newest tag under the old scheme, cleared once it adopts. `PATCH` advances independently per component, so two components can hold the same version number — the pair *(version, component)* is the unique key.

## Release Index — `mantle-v1.7`

- **Upgrade** — whether an operator has to act: `required` / `recommended` / `optional`.
- **Consensus** — whether the release changes consensus or state transition. `none` is a commitment, not a default.

| Version | Component | Date | Upgrade | Consensus | Summary |
|---|---|---|---|---|---|
| [`mantle-v1.7.0`](https://github.com/mantle-xyz/op-succinct/releases/tag/mantle-v1.7.0) | op-succinct | 2026-12-09 | recommended | none | Upstream op-succinct v3.12.0 → v3.14.2 on the kona v1.8.0 line: pins mantle-v2 `v1.7.0` and revm `v113-mantle.1` (the reth `mantle-v1.7.0` pair); deposit-only fallback only on a proven-invalid payload (upstream #1009); opt-in mTLS for network proving. **Both vkeys change** (range `0x19b3b042…`, aggregation `0x007241bd…`): update them on the L2OutputOracle in one Safe transaction before deploying. `rollupConfigHash` unchanged |
| [`mantle-v1.7.0`](https://github.com/mantle-xyz/reth/releases/tag/mantle-v1.7.0) | reth | 2026-12-09 | recommended | none | reth takes over the RPC duties served by op-geth: historical RPC forwarding, proofs-history `eth_getProof`, tracer fixes; the preconf whitelist is read from the PreconfWhitelist contract (`--preconf.whitelist-contract` replaces `--preconf.from` / `--preconf.to`); txpool fixes. Pins revm `v113-mantle.1`, revm-inspectors `v0.41.4-mantle.1`, mantle-v2 `v1.7.0`. Historical replay of Sepolia and mainnet blocks shows no state differences |
| [`v1.7.0`](https://github.com/mantle-xyz/mantle-v2/releases/tag/v1.7.0) | mantle-v2 | 2026-12-09 | optional | none | Rust crates for reth `mantle-v1.7.0` (op-revm, alloy-op-evm with the access-list gas fix for RPC-built transactions, op-alloy; revm pinned to `v113-mantle.1`), PreconfWhitelist proxy deployment script, gas-oracle token ratio update bounds. op-node, op-batcher and op-proposer code is unchanged |

<!-- Insert new rows directly below the header, newest first. One line per release;
     group by user-visible change, not per PR. Detail belongs in the release note. -->

### Archived rounds

| Round | Code name | Releases |
|---|---|---|
| `mantle-v1.6` | — (no network upgrade) | [docs/versions/mantle-v1.6.md](docs/versions/mantle-v1.6.md) |

When a round closes, the index above moves verbatim to `docs/versions/<mantle-vX.Y>.md` and gains a row here — so this file only ever carries the current round, at a fixed size no matter how many rounds pass.
