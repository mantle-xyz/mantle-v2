# op-fetcher

Read L1 contract addresses and roles from the SystemConfig and L1StandardBridge proxies.
The fetcher pins all RPC reads to the same L1 block hash. It uses legacy getters for
Mantle's Portal and L2OutputOracle and omits `faultProofs` when the Portal has no
respected game type. The JSON keeps the existing Mantle address fields. Fields without
a corresponding getter retain their zero values.

Go callers can use `op-fetcher/fetch.NewFetcher` and call `Config()` on the returned
`chaininfo.Info` to get the CLI output structure. These packages replace
`op-fetcher/pkg/fetcher/fetch` and its `script` subpackage.

## Usage

Run from the `op-fetcher` directory. The command prints JSON to stdout. Pass
`--output-file <path>` to write the result to a file instead.

```
go run ./cmd fetch \
  --l1-rpc-url "<l1-rpc-url>" \
  --system-config "<system-config-proxy-address>" \
  --l1-standard-bridge "<l1-standard-bridge-proxy-address>"
```
