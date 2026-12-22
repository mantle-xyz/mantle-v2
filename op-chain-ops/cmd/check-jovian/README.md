# check-jovian

This command checks Mantle's Arsia upgrade. It keeps the upstream command name.
Run it from the repository root against a Mantle L2 execution RPC endpoint.

```bash
export CHECK_JOVIAN_L2=http://localhost:9545
go run ./op-chain-ops/cmd/check-jovian all
```

| Subcommand | Check |
| --- | --- |
| `contracts gpo` | GasPriceOracle reports that Arsia is active. |
| `contracts l1block` | L1Block returns a nonzero DA footprint gas scalar. |
| `block` | The DA footprint computed from the raw L2 transactions matches the block header. |
| `extra-data` | The header carries valid EIP-1559 and minimum base fee parameters. |

The block check reads the latest block by default. When the DA footprint is
zero, a matching header alone cannot confirm activation. Set
`CHECK_JOVIAN_SECRET_KEY` only to send a transaction to yourself on a test
network. With this option, `block` and `all` spend gas and check the block
identified by the transaction receipt.
