# EIP-8430 reference vectors

Rust and SDK tests can consume `v1.json` directly. The generator uses the Base consensus and intrinsic gas crates at commit `a3ea2432f6037b12ed6573f99e4a7391579fcd31`. It has its own Cargo workspace and lockfile.

The devnet chain ID is 1337. The block timestamp is 1800000000 seconds. Alice, Bob and Carol use the public fixture secp256k1 scalars 1, 2 and 3. Wire quantities in `body` are hexadecimal strings. Gas breakdowns are JSON integers.

- `transactions` contains four payment modes (A implicit self-pay, B open, C explicit self-pay, D named sponsor) across nonce keys 0, 7 and MAX. Each case is evaluated independently with the account or lane at the declared sequence and sufficient funds.
- `relatedTransactions` contains two alternatives to BM. Changing the open payer or re-signing with a higher fee cap produces a different transaction hash and the same replay ID.
- `invalidTransactions` records Mantle's expected rejection stage. A second delegation fails during Mantle decoding. A wrong prefix on a named sender fails during authorization. Both raw values decode in the pinned Base implementation and fail its structural check.

Run these commands from this directory with Rust 1.96 or later, Python 3 and Foundry `cast`. The first command regenerates the data in a temporary file for comparison. The Python check independently reconstructs the signing preimages, full transaction encoding and gas components, and verifies the signatures.

```sh
cargo +stable run --locked --quiet --manifest-path generator/Cargo.toml > v1.generated.json &&
    cmp v1.generated.json v1.json
python3 verify.py
```
