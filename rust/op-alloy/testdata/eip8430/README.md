# EIP-8430 reference vectors

Rust and SDK tests can consume `v1.json` directly. The generator uses the Base consensus and intrinsic gas crates at commit `a3ea2432f6037b12ed6573f99e4a7391579fcd31`. It has its own Cargo workspace and lockfile.

The devnet chain ID is 1337. The reference block timestamp is 1800000000 seconds. Alice, Bob and Carol use the public fixture secp256k1 scalars 1, 2 and 3. Wire quantities in `body` are hexadecimal strings. Gas breakdowns and block timestamps are JSON integers.

## Signed transactions and time checks

- `transactions` contains four payment modes (A implicit self-pay, B open, C explicit self-pay, D named sponsor) across nonce keys 0, 7 and MAX. Evaluate each independently with sufficient funds and the account or lane at the declared sequence. A0 has empty calls. B0 and C0 resolve to Alice as payer. D7 starts at sequence 1.
- `relatedTransactions` contains the BM alternatives. Changing the open payer or re-signing with a higher fee cap produces a different transaction hash and the same replay ID.
- `boundaryTransactions` supplies signed controls referenced by ID. `timeChecks` applies only the time rules to the referenced raw at the given block timestamp. Compare `consensusTimeValid` and `poolTimeValid` separately. Ordinary nonce permits equality at expiry. MAX requires a future expiry within 30 seconds for consensus and within 20 seconds for pool admission. The seconds/milliseconds pairs encode the same instants with different signing hashes.

## Rejection fixtures

Each entry in `invalidTransactions` has a stable `id`, a signed control ID in `source`, and the complete failing `raw`. Assert the **first** failure at the stage named by `mantleRejectAt`. Its v1 enum has three values.

| Value | Consumer assertion |
| --- | --- |
| `decode` | The canonical transaction decoder rejects a leading zero in the chain ID, a nonzero single-byte payer, a 19- or 21-byte sender or payer, the 20-byte zero payer, 1,025 phases, two delegations, unknown delegation tag 2 or 3, or bytes after the envelope. The pinned Base decoder accepts two delegations and rejects them in structural validation. Mantle rejects them during decode under TD §3.1. |
| `authorization` | Decode the raw and then reject its authorization. Cases cover unexpected payer auth on implicit self-pay, wrong k1 prefixes and lengths for both roles, swapped 65/85-byte authorization formats, noncanonical recovery IDs, high s, named payer mismatch and the wrong signing domain. |
| `consensus` | Decode and verify the signatures, then reject chain ID 5000 on devnet, a saturated account or lane sequence, MAX with nonzero sequence or missing expiry, or delegation on a nonzero key. For the last case, simulation expects `invalidParams` (JSON-RPC −32602). |

The generator edits canonical fields of signed controls and re-signs every required authorization when a body field changes. The zero-address payer case starts with the one-byte open payer and carries valid sender and sponsor signatures over the edited body. For the trailing-byte case it appends one byte after the complete envelope. The independent verifier compares the raw against its control, checks the intended field and checks the signatures against their relevant preimages.

The four authorization mode-mismatch cases keep the original signing digest and signature. Named identities require the 20-byte k1 prefix. A recovered sender or open payer requires the bare signature. The verifier checks that each modified authorization verifies under the opposite format and fails under the format required by the transaction.

The chain ID 1337 has canonical RLP field `82 05 39`. The leading-zero case uses `83 00 05 39`, so the field consumes exactly its declared length and represents the same integer. A typed integer decoder must reject it.

## Receipts and Mantle-specific expectations

- `receipts` contains independent full-commit, partial-commit and empty-calls scenarios. `phaseLogs` lists the logs each phase would emit before rollback. Encode only the logs from the first `committedPhases` phases. The Base receipt encoder produces the typed `raw` and the verifier recomputes the logs bloom and five RLP fields. `cumulativeGasUsed` is an input to each encoding example.
- `nonceManager` pins the Mantle ERC-7201 namespace, address, four storage roots, lane and seen mapping examples, and the last ring index wrapping to zero.
- `settlements` contains standalone TD §3.3 arithmetic examples for a distinct sender and payer. Each phase counter is signed. Count all spent gas and only committed refunds. The L1 fee is a supplied Arsia quote of 700 base units. The operator scalar is 1 and the constant is 9. The expected fields include the required balance, precharge, refund, payer net cost and vault credits. These inputs exercise fee distribution independently of L1 compression and call execution.

## Native precompile gas vectors

`precompile-gas-v1.json` contains 25 independent direct call frames under MantleEIP8430Upgrade. The 15 Nonce Manager cases cover TD §3.6. The 10 transaction-context cases cover TD §3.5. The generator runs both Base dispatchers at the revision in `baseCommit`, using a fresh Cobalt storage provider and journal for each case. The Python verifier independently reconstructs the selectors, ABI inputs, return data, gas and slot warmth.

| Field | Interpretation |
| --- | --- |
| `baseCommit`, `expectedSource`, `baseObservation` | For 24 cases, `base-dispatch` identifies the measured Base output. For `max-constant`, `expected` follows Mantle TD §3.6 and `baseObservation` records Base running out of gas on the cold slot. |
| `addresses`, `target` | Resolve the named precompile to its fixed Mantle address. |
| `prestate` | Initialize the ordinary lane for `account` and seed the MAX lane slot with 9. Mantle's MAX query returns a zero word without reading that slot. |
| `transaction` | Present on transaction-context calls. For `native`, set the sender/payer transient slots from `transactionSender` and `transactionPayer`, with the sender as origin. For `ordinary`, start with both slots zero and use `ordinaryOrigin` as the outer transaction origin. |
| `calldata`, `value`, `forwardedGas` | Hex input bytes including the selector, call value in base units and the budget available inside the precompile. Outer CALL setup and transaction intrinsic gas are accounted for separately. |
| `initialSlot`, `expected.slotWarmAfter` | Start each case from its own journal. Set the queried nonce slot to `cold` or `warm`. For `none`, no slot is observed and the expected flag is false. |
| `expected.status`, `expected.returnData`, `expected.frameGasUsed` | Compare the outcome (`return`, `revert`, `outOfGas`), exact return or revert bytes and frame gas used. Out of gas consumes the forwarded budget and returns empty bytes. |

For `aa01`, the standard 68-byte input costs 18 gas, plus 2,100 or 100 for a cold or warm lane read. Trailing calldata contributes to the input charge. Nonzero address padding in a full 68-byte input reverts with the four-byte getter selector after charging 18 gas, leaving the lane cold. For `aa02`, nonzero value takes precedence over selector decoding. Selector errors revert at zero internal gas. A successful getter returns one ABI word for 3 gas. The ordinary sender and payer cases exercise the origin fallback separately.

## Reproduction

From this directory, use Rust 1.96 or later, Python 3 and Foundry `cast`. The verifier reconstructs the signing preimages, full encodings, storage keys and gas components. It enforces low s and recovery IDs 27 or 28 before checking signatures.

```sh
cargo +stable run --locked --quiet --manifest-path generator/Cargo.toml > /tmp/eip8430-v1.generated.json &&
    cmp /tmp/eip8430-v1.generated.json v1.json
cargo +stable run --locked --quiet --manifest-path generator/Cargo.toml -- --precompile-gas > /tmp/eip8430-precompile.generated.json &&
    cmp /tmp/eip8430-precompile.generated.json precompile-gas-v1.json
python3 verify.py
typos --config ../../../typos.toml .
```
