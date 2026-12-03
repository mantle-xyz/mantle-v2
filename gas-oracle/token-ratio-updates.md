# Token ratio updates

## 1. Service entry points

The CLI calls `NewGasPriceOracle` to connect to L1 and L2, check the operator,
prepare the signing backend and read the on-chain ratio. Only then does it
start the market data client. `Start` launches a separate loop to submit
updates. The two loops communicate through `LatestQuote`, which returns the
latest published ratio and whether the client has observed valid prices.

## 2. An unresponsive RPC can block subsequent updates

### 2.1 Startup and update deadlines

The oracle submits updates serially. A node can accept a connection and leave
a contract read or transaction request waiting indefinitely. Market collection
can continue while the on-chain ratio stays unchanged.

In `oracle/gas_price_oracle.go`, startup chain reads share a 90-second
deadline. Each attempt gets up to 10 seconds, and failed attempts are retried
at one-second intervals within the remaining time. Failure to read the initial
ratio returns an error to the CLI. The update loop reads the contract's fee
`Scalar` for metrics each round, so a transient scalar read error ends that
round without terminating the process.

Each tick gives the whole update 30 seconds. The default polling interval is
15 seconds. A slow round can finish after the next tick, and ticker events can
be dropped while the loop is busy.

```go
ctx, cancel := context.WithTimeout(g.ctx, updateTimeout)
err := g.updateTokenRatio(ctx, g.makeOpts(ctx))
cancel()
```

### 2.2 Signing, broadcasting and receipts

`newTransactOpts` in `oracle/token_ratio.go` selects the signing backend at
startup. Each round creates fresh transaction options and a signing callback
that captures the round context. Contract reads, gas and nonce queries, remote
signing, broadcasting and optional receipt polling all use the remaining time.
AWS KMS signing also has a 10-second limit. GCP receives the round context
through its signing callback. Local signing uses the configured private key.

The binding signs the transaction with `NoSend` enabled. The oracle then
broadcasts the signed transaction explicitly. A broadcast error includes its
hash because a node can accept the transaction before its response times out.
When receipt waiting is enabled, a missing receipt is polled every 300
milliseconds until the round ends. Explicitly setting `wait-for-receipt=false`
finishes the round after a successful broadcast.

### 2.3 Market data requests and concurrent readers

Quote collection runs on its own schedule and queries sources sequentially.
A stalled source used to prevent the client from publishing subsequent quotes.
Each DEX call and CEX HTTP request now has a 10-second limit and observes
service cancellation. A full collection cycle can take longer than 10 seconds.

The collector fetches prices before acquiring the write lock. It then validates
the prices and publishes the ratio and its readiness flag together. The update
loop reads both under the corresponding read lock.

## 3. A restart can move the on-chain ratio away from the market

### 3.1 Startup baseline and first publication

The previous market client started from 4000. With a five-percent limit on each
price change, the first update after restart could move a correct on-chain ratio
toward that default. Startup now divides the contract value by the configured
`TokenRatioScalar` to recover a baseline in market units. The update loop
applies the same multiplier when it converts a quote back to contract units.
The contract's fee `Scalar` is a separate value.

For example, an on-chain value of 16000 and a multiplier of 2 produce a
baseline of 8000. A first market observation of 9000 is limited to 8400,
making 16800 the candidate on-chain value. The configured significance
threshold determines whether to submit it. A zero baseline allows the first
valid quote to establish the ratio within the global bounds.

### 3.2 Missing prices and successive updates

Startup leaves the quote unready until both ETH and MNT prices are valid.
This prevents failed sources from turning the old default prices into a
publishable ratio. After the first publication, one missing price can use
its last valid observation. If both prices are unavailable, the collector
returns an error and retains the previous quote. Readiness records whether
a valid quote has ever been published and carries no expiry time.

The client applies the five-percent change limit to the most recently
published ratio, then applies the global bounds. This lets the next
observation use the immediately preceding value. DEX conversion requires
both ETH/MNT and ETH/USDT. If ETH/USDT fails, the DEX source contributes
neither USD price, preventing an MNT-denominated quote from entering the
ETH price median.
