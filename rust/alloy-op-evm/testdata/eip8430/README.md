# MantleEIP8430Upgrade execution fixtures

`block-v1.json` describes a complete parent state and a block on chain 1337. Replay the three signed EIP-2718 envelopes in order. Each transaction records its consensus receipt bytes and its root calls in execution order. Their recorded journal depth is one under the synthetic transaction root. The actual EVM frame starts at depth zero. The call gas is the gas spent inside the frame, before transaction-level floor and refund accounting. Reverted calls have a trace entry. Only committed phases contribute logs to the receipt.

| Transaction | Committed phases | Status | Root calls |
|---|---:|---|---|
| A0 | 0 | Success | Empty |
| B7 | 1 | Revert | First succeeds, second reverts |
| DM | 2 | Success | Both succeed |

The block executor tests compare the state and receipts roots in the fixture for activation at genesis and at the fixture block timestamp. The reth EVM tests consume the same file through the `alloy-op-evm/test-utils` feature. P4 can consume `rootCalls` for inspector traces. P5 can consume `receipt` for flashblocks replay. P6 can compare the block roots and the pre-block manager state in the activation test.

`simulation-v1.json` uses the block fixture parent and contains five RPC request objects. The executor test parses each request and checks the sender, payer and fee debit with and without an inspector. The two open-payment cases distinguish a recovered signer from the placeholder. P4 can reuse the same JSON for its HTTP methods.

The compensation test uses the P0 Alice and Bob keys and the runtime in `compensation-token.yul`. With 99 token units, a transfer of 100 reverts with byte `0x01`. With 100 units, the identical signed transaction calls the second contract and emits its log. Both runs check payer and vault balances with nonzero L1 and operator fees. Rebuild the runtime with Solidity 0.8.30 using `solc --strict-assembly --optimize --bin compensation-token.yul`.

Run the Mantle tests from the Rust workspace and the reth test from its checkout.

```sh
cargo test --locked --all-features -p alloy-op-evm block::tests::eip8430
cargo test --locked --all-features -p op-revm eip8430
python3 op-alloy/testdata/eip8430/verify.py
```

```sh
cargo test --locked -p reth-optimism-evm --lib eip8430
```

The shared P0 transaction inputs come from `f85d8f519` and the 25 precompile cases from `f9b36f87e` in mantle-v2. The tests cover five consensus-stage rejections and all 25 block time checks. The P3 pool policy uses its own admission window.
