# Scripting Engine

OP Deployer runs Solidity deployment scripts with Forge. Go loads the selected release
artifacts and checks the input and output types against the script ABI before deployment.
Keep the Forge executable on the PATH and use the contract bundle for the intended network.

## Genesis deployments

The L1 genesis pipeline runs each stage offline. Forge loads the allocations from the
previous stage and exports the resulting state. Go carries balances, code, storage and
nonces between stages and seals the genesis block. L2 genesis uses a separate offline
Forge run for each chain.

## Live deployments

Forge simulates each script against a pinned L1 block without a private key. Go validates
the returned data, chain ID, sender and nonce sequence before the broadcaster signs and
submits transactions. Read-only scripts must produce no transactions.

A pending nonce change can trigger a fresh simulation before the first send. Once sending
begins, a failed transaction stops the run. Check the confirmed transactions and saved
deployment state before resuming.

## Contract bundles

Mantle and OP releases expose different scripts. For OP-only deployment tests, set
`OP_INTEROP_ARTIFACTS` to the OP release's `forge-artifacts` directory.
