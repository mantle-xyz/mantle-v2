//! [MANTLE] Compares three ways to read an L2 block's transactions from a live execution client.
//! Read-only; ignored by default.
//!
//! 1. `typed`: `eth_getBlockByNumber(n, true)` decoded into Mantle's op-alloy types and re-encoded
//!    with `encoded_2718`, the way Base's batcher reads blocks.
//! 2. `raw_txs`: `eth_getBlockByNumber(n, false)` plus `debug_getRawTransactions(hash)`, the
//!    batcher's `RpcPollingSource`.
//! 3. `raw_block`: `debug_getRawBlock(n)`, the RLP of the whole block.
//!
//! It also reads every block through the batcher's own [`RpcPollingSource`] (which uses
//! `debug_getRawBlock`) and checks it returns the same header and transactions.
//!
//! For every block it checks that the three give the same transaction bytes, and that each
//! header hashes to the block hash; then it reports latency and response size per method.
//!
//! ```text
//! CMP_L2_RPC=<url> CMP_START=<n> CMP_COUNT=500 \
//!   cargo test -p batcher-service --test fetch_compare -- --ignored --nocapture
//! # or a list of block numbers, one per line:
//! CMP_L2_RPC=<url> CMP_BLOCKS_FILE=blocks.txt cargo test ...
//! ```

use std::{
    collections::BTreeMap,
    time::{Duration, Instant},
};

use alloy_eips::eip2718::Encodable2718;
use alloy_network::Ethereum;
use alloy_primitives::{B256, Bytes, keccak256};
use alloy_provider::{Provider, RootProvider};
use alloy_rlp::Header as RlpHeader;
use alloy_rpc_types_eth::Block;
use alloy_trie::root::ordered_trie_root_encoded;
use batcher_service::RpcPollingSource;
use batcher_source::PollingSource;
use serde_json::Value;

/// One JSON-RPC call: its result, the size of the result as compact JSON, and its latency.
async fn call(
    provider: &RootProvider<Ethereum>,
    method: &'static str,
    params: Value,
) -> (Value, usize, Duration) {
    let started = Instant::now();
    let value: Value = provider
        .raw_request(method.into(), params)
        .await
        .unwrap_or_else(|e| panic!("{method}: {e}"));
    let elapsed = started.elapsed();
    let size = serde_json::to_string(&value).unwrap().len();
    (value, size, elapsed)
}

/// Splits one RLP item off the front of `buf`, returning it with its own RLP header.
fn take_item<'a>(buf: &mut &'a [u8]) -> (&'a [u8], RlpHeader, usize) {
    let start = *buf;
    let header = RlpHeader::decode(buf).expect("rlp header");
    let header_len = start.len() - buf.len();
    let total = header_len + header.payload_length;
    *buf = &start[total..];
    (&start[..total], header, header_len)
}

/// The RLP header and the EIP-2718 transactions of a block's RLP. In a block, a legacy
/// transaction is an RLP list and a typed one an RLP string wrapping its 2718 bytes.
fn split_block(raw: &[u8]) -> (Vec<u8>, Vec<Bytes>) {
    let mut outer = raw;
    let (block, _, header_len) = take_item(&mut outer);
    assert!(outer.is_empty(), "trailing bytes after the block");
    let mut body = &block[header_len..];
    let (header, _, _) = take_item(&mut body);
    let (txs, txs_header, txs_header_len) = take_item(&mut body);
    assert!(txs_header.list, "transactions are a list");
    let mut items = &txs[txs_header_len..];
    let mut out = Vec::new();
    while !items.is_empty() {
        let (item, h, hl) = take_item(&mut items);
        out.push(if h.list {
            Bytes::copy_from_slice(item)
        } else {
            Bytes::copy_from_slice(&item[hl..])
        });
    }
    (header.to_vec(), out)
}

fn type_label(tx: &[u8]) -> String {
    if tx[0] >= 0xc0 { "legacy".into() } else { format!("0x{:02x}", tx[0]) }
}

#[derive(Default)]
struct Stats {
    latency: Vec<Duration>,
    bytes: Vec<usize>,
}

impl Stats {
    fn report(&mut self, name: &str) {
        self.latency.sort();
        let pct = |p: f64| self.latency[((self.latency.len() as f64 - 1.0) * p).round() as usize];
        let mean_bytes = self.bytes.iter().sum::<usize>() as f64 / self.bytes.len() as f64;
        println!(
            "{name:<10} p50 {:>7.1?}  p90 {:>7.1?}  p99 {:>7.1?}  max {:>7.1?}  mean size {:>9.0} B",
            pct(0.5),
            pct(0.9),
            pct(0.99),
            self.latency.last().unwrap(),
            mean_bytes
        );
    }
}

/// `CMP_BLOCKS_FILE` (one block number per line), or `CMP_COUNT` blocks from `CMP_START`.
fn blocks_to_compare() -> Vec<u64> {
    std::env::var("CMP_BLOCKS_FILE").map_or_else(
        |_| {
            let start: u64 = std::env::var("CMP_START").unwrap().parse().unwrap();
            let count: u64 =
                std::env::var("CMP_COUNT").unwrap_or_else(|_| "500".into()).parse().unwrap();
            (start..start + count).collect()
        },
        |file| {
            std::fs::read_to_string(file)
                .unwrap()
                .lines()
                .filter(|l| !l.trim().is_empty())
                .map(|l| l.trim().parse().unwrap())
                .collect()
        },
    )
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "reads a live execution client; set CMP_L2_RPC"]
async fn compare_block_fetch_methods() {
    let url: url::Url = std::env::var("CMP_L2_RPC").expect("CMP_L2_RPC").parse().unwrap();
    let provider = RootProvider::<Ethereum>::new_http(url);
    let source = RpcPollingSource::new(std::sync::Arc::new(provider.clone()));
    let blocks = blocks_to_compare();

    let (mut typed, mut raw_txs, mut raw_block) =
        (Stats::default(), Stats::default(), Stats::default());
    let mut types: BTreeMap<String, usize> = BTreeMap::new();
    let mut failures: Vec<String> = Vec::new();
    let (mut tx_total, mut typed_decode_errors) = (0, 0);

    for (i, &n) in blocks.iter().enumerate() {
        let tag = Value::String(format!("{n:#x}"));
        // Rotate the order so no method always runs first (connection warm-up, caching).
        let mut results: [Option<(Value, usize, Duration)>; 4] = [None, None, None, None];
        for k in 0..3 {
            match (i + k) % 3 {
                0 => {
                    results[0] = Some(
                        call(&provider, "eth_getBlockByNumber", serde_json::json!([tag, true]))
                            .await,
                    )
                }
                1 => {
                    let header =
                        call(&provider, "eth_getBlockByNumber", serde_json::json!([tag, false]))
                            .await;
                    let hash = header.0["hash"].clone();
                    assert!(!hash.is_null(), "block {n}: eth_getBlockByNumber returned null");
                    results[1] = Some(header);
                    results[2] = Some(
                        call(&provider, "debug_getRawTransactions", serde_json::json!([hash]))
                            .await,
                    );
                }
                _ => {
                    results[3] =
                        Some(call(&provider, "debug_getRawBlock", serde_json::json!([tag])).await)
                }
            }
        }
        let [full, light, raws, rlp] = results.map(Option::unwrap);

        // 2. raw_txs: header plus raw transactions, as the batcher's source reads them.
        let light_block: Block = serde_json::from_value(light.0.clone()).unwrap();
        let hash: B256 = light_block.header.hash;
        if light_block.header.inner.hash_slow() != hash {
            failures.push(format!("block {n}: rpc header does not hash to {hash}"));
        }
        let raw: Vec<Bytes> = serde_json::from_value(raws.0.clone()).unwrap();
        if ordered_trie_root_encoded(&raw) != light_block.header.inner.transactions_root {
            failures.push(format!("block {n}: raw transactions do not match transactions_root"));
        }
        raw_txs.latency.push(light.2 + raws.2);
        raw_txs.bytes.push(light.1 + raws.1);

        // 1. typed: Mantle op-alloy types, re-encoded.
        match serde_json::from_value::<Block<op_alloy_rpc_types::Transaction>>(full.0.clone()) {
            Ok(block) => {
                let reencoded: Vec<Bytes> = block
                    .transactions
                    .into_transactions()
                    .map(|tx| tx.inner.inner.inner().encoded_2718().into())
                    .collect();
                if reencoded != raw {
                    let first = reencoded.iter().zip(&raw).position(|(a, b)| a != b);
                    failures.push(format!(
                        "block {n}: typed re-encoding differs from raw (counts {} vs {}, first \
                         differing index {first:?})",
                        reencoded.len(),
                        raw.len()
                    ));
                }
                if block.header.inner.hash_slow() != hash {
                    failures.push(format!("block {n}: typed header does not hash to {hash}"));
                }
            }
            Err(e) => {
                typed_decode_errors += 1;
                failures.push(format!("block {n}: typed decode failed: {e}"));
            }
        }
        typed.latency.push(full.2);
        typed.bytes.push(full.1);

        // 3. raw_block: the whole block's RLP.
        let block_rlp: Bytes = serde_json::from_value(rlp.0.clone()).unwrap();
        let (header_rlp, block_txs) = split_block(&block_rlp);
        if keccak256(&header_rlp) != hash {
            failures.push(format!("block {n}: raw block header does not hash to {hash}"));
        }
        if block_txs != raw {
            failures.push(format!("block {n}: raw block transactions differ from raw txs"));
        }
        raw_block.latency.push(rlp.2);
        raw_block.bytes.push(rlp.1);

        // The batcher's source.
        match source.block_by_number(n).await {
            Ok(block) => {
                if block.header.hash_slow() != hash {
                    failures.push(format!("block {n}: source header does not hash to {hash}"));
                }
                if block.body.transactions != raw {
                    failures.push(format!("block {n}: source transactions differ from raw"));
                }
            }
            Err(e) => failures.push(format!("block {n}: source failed: {e}")),
        }

        tx_total += raw.len();
        for tx in &raw {
            *types.entry(type_label(tx)).or_default() += 1;
        }
    }

    println!(
        "\nblocks {} (from {} to {}), transactions {tx_total}",
        blocks.len(),
        blocks[0],
        blocks.last().unwrap()
    );
    println!("transaction types: {types:?}");
    typed.report("typed");
    raw_txs.report("raw_txs");
    raw_block.report("raw_block");
    println!("typed decode errors: {typed_decode_errors}");
    println!("mismatches: {}", failures.len());
    for f in failures.iter().take(20) {
        println!("  {f}");
    }
    assert!(failures.is_empty(), "{} mismatches", failures.len());
}
