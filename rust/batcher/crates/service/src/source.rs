//! RPC-based source for fetching L2 blocks by number.
//!
//! [MANTLE] Rewritten. Base fetched full blocks (`eth_getBlockByNumber(n, true)`) and decoded every
//! transaction into its own envelope type, which must know every transaction type the chain
//! carries. The batcher instead reads the block's RLP with `debug_getRawBlock` and keeps the
//! transactions as raw EIP-2718 bytes, so a transaction type its dependencies do not know yet
//! (EIP-8430's `0x79`, or any later one) is batched unchanged.
//!
//! Measured on Mantle mainnet and sepolia-qa2 reth (1,159 blocks, 2,925 transactions; see
//! `tests/fetch_compare.rs`): the transactions are byte-identical to Base's typed reading, in one
//! call, with the smallest response. `debug_getRawBlock` is served by reth and op-geth alike;
//! `debug_getRawTransactions` is not served by op-geth.

use std::sync::Arc;

use alloy_consensus::{BlockBody, Header};
use alloy_eips::BlockNumberOrTag;
use alloy_network::Ethereum;
use alloy_primitives::{Bytes, keccak256};
use alloy_provider::{Provider, RootProvider};
use alloy_rlp::{Decodable, Header as RlpHeader};
use alloy_transport::{RpcError, TransportErrorKind};
use alloy_trie::root::ordered_trie_root_encoded;
use async_trait::async_trait;
use batcher_source::{L2Block, PollingSource, SourceError};

/// The JSON-RPC error code reth answers `debug_getRawBlock` with for a block it does not have
/// ("Resource not found", EIP-1474). op-geth answers with empty bytes instead.
const RESOURCE_NOT_FOUND: i64 = -32001;

/// Reads an L2 block with `debug_getRawBlock(n)`, the RLP of the whole block, so that no
/// transaction is ever decoded and header and transactions come from one consistent read.
///
/// Before a block is handed out, the header decoded from the RLP must re-encode to the same
/// bytes (a header field the decoder does not know would otherwise change the hash the encoder
/// links blocks by), and the transactions must hash to the header's `transactions_root`.
#[derive(derive_more::Debug)]
pub struct RpcPollingSource {
    /// The sequencer's execution client.
    #[debug(skip)]
    provider: Arc<RootProvider<Ethereum>>,
}

impl RpcPollingSource {
    /// Create a new [`RpcPollingSource`] over the sequencer's execution client, which must
    /// expose the `debug` namespace.
    pub const fn new(provider: Arc<RootProvider<Ethereum>>) -> Self {
        Self { provider }
    }
}

#[async_trait]
impl PollingSource for RpcPollingSource {
    async fn block_by_number(&self, number: u64) -> Result<L2Block, SourceError> {
        let raw: Bytes = match self
            .provider
            .raw_request("debug_getRawBlock".into(), (BlockNumberOrTag::Number(number),))
            .await
        {
            Ok(raw) => raw,
            Err(RpcError::ErrorResp(payload)) if payload.code == RESOURCE_NOT_FOUND => {
                return Err(SourceError::BlockUnavailable(number));
            }
            Err(error) => return Err(SourceError::Provider(rpc_error(error))),
        };
        if raw.is_empty() {
            return Err(SourceError::BlockUnavailable(number));
        }
        decode_block(number, &raw)
    }
}

fn rpc_error(error: RpcError<TransportErrorKind>) -> String {
    format!("debug_getRawBlock: {error}")
}

/// Splits the next RLP item off `buf`: the item with its own RLP header, its header, and the
/// header's length.
fn take_item<'a>(buf: &mut &'a [u8]) -> alloy_rlp::Result<(&'a [u8], RlpHeader, usize)> {
    let start = *buf;
    let header = RlpHeader::decode(buf)?;
    let header_len = start.len() - buf.len();
    let total = header_len + header.payload_length;
    if total > start.len() {
        return Err(alloy_rlp::Error::InputTooShort);
    }
    *buf = &start[total..];
    Ok((&start[..total], header, header_len))
}

/// Decodes block `number` from its RLP `[header, transactions, ...]`. In a block, a legacy
/// transaction is an RLP list, and a typed one an RLP string holding its EIP-2718 bytes.
fn decode_block(number: u64, raw: &[u8]) -> Result<L2Block, SourceError> {
    let malformed = |what: &str, e: alloy_rlp::Error| {
        SourceError::Provider(format!("block {number}: malformed block RLP ({what}): {e}"))
    };

    let mut outer = raw;
    let (block, block_header, block_header_len) =
        take_item(&mut outer).map_err(|e| malformed("block", e))?;
    if !block_header.list || !outer.is_empty() {
        return Err(malformed("block", alloy_rlp::Error::UnexpectedString));
    }
    let mut fields = &block[block_header_len..];
    let (header_rlp, _, _) = take_item(&mut fields).map_err(|e| malformed("header", e))?;
    let (txs_rlp, txs_header, txs_header_len) =
        take_item(&mut fields).map_err(|e| malformed("transactions", e))?;
    if !txs_header.list {
        return Err(malformed("transactions", alloy_rlp::Error::UnexpectedString));
    }

    // alloy's decoder refuses a header with a field it does not know, or a non-canonical
    // encoding. The re-encoding check below only guards against that decoder ever turning
    // lenient: no input reaching it is known to fail it (one keccak per block).
    let mut header_buf = header_rlp;
    let header = Header::decode(&mut header_buf).map_err(|e| malformed("header", e))?;
    let hash = keccak256(header_rlp);
    if !header_buf.is_empty() || header.hash_slow() != hash {
        return Err(SourceError::Provider(format!(
            "block {number}: header {hash} does not re-encode to its RLP, a header field is \
             unknown to the decoder"
        )));
    }
    if header.number != number {
        return Err(SourceError::Provider(format!(
            "block {number}: node returned block {}",
            header.number
        )));
    }

    let mut items = &txs_rlp[txs_header_len..];
    let mut transactions = Vec::new();
    while !items.is_empty() {
        let (item, item_header, item_header_len) =
            take_item(&mut items).map_err(|e| malformed("transaction", e))?;
        let tx = if item_header.list { item } else { &item[item_header_len..] };
        transactions.push(Bytes::copy_from_slice(tx));
    }
    let root = ordered_trie_root_encoded(&transactions);
    if root != header.transactions_root {
        return Err(SourceError::Provider(format!(
            "block {number}: transactions root {root} != header {}",
            header.transactions_root
        )));
    }
    Ok(L2Block { header, body: BlockBody { transactions, ..Default::default() } })
}

#[cfg(test)]
mod tests {
    use alloy_primitives::B256;
    use alloy_rlp::{BufMut, Encodable};
    use jsonrpsee::{
        RpcModule,
        server::{Server, ServerHandle},
        types::ErrorObjectOwned,
    };

    use super::*;

    /// A deposit, a type no crate in this tree knows (`0x79`), and a legacy transaction (an RLP
    /// list): the source neither decodes nor filters any of them.
    fn transactions() -> Vec<Bytes> {
        vec![
            Bytes::from_static(&[0x7e, 0xc0]),
            Bytes::from_static(&[0x79, 0xde, 0xad, 0xbe, 0xef]),
            Bytes::from_static(&[0xc3, 0x01, 0x02, 0x03]),
        ]
    }

    fn header(number: u64, committed: &[Bytes]) -> Header {
        Header {
            number,
            parent_hash: B256::repeat_byte(0x11),
            timestamp: 1_700_000_000,
            transactions_root: ordered_trie_root_encoded(committed),
            ..Default::default()
        }
    }

    /// The RLP of a block `[header, transactions, ommers]`, as a node stores it: a legacy
    /// transaction inline, a typed one as an RLP string.
    fn block_rlp(header_rlp: &[u8], txs: &[Bytes]) -> Bytes {
        let mut tx_list = Vec::new();
        for tx in txs {
            if tx[0] >= 0xc0 { tx_list.put_slice(tx) } else { tx.as_ref().encode(&mut tx_list) }
        }
        let mut fields = header_rlp.to_vec();
        RlpHeader { list: true, payload_length: tx_list.len() }.encode(&mut fields);
        fields.extend_from_slice(&tx_list);
        RlpHeader { list: true, payload_length: 0 }.encode(&mut fields);
        let mut out = Vec::new();
        RlpHeader { list: true, payload_length: fields.len() }.encode(&mut out);
        out.extend_from_slice(&fields);
        out.into()
    }

    fn encoded(header: &Header) -> Vec<u8> {
        let mut out = Vec::new();
        header.encode(&mut out);
        out
    }

    /// Serves `debug_getRawBlock` with `answer`. A real server rather than a mock, because the
    /// client checks each answer's request id.
    async fn serve(answer: Result<Bytes, ErrorObjectOwned>) -> (RpcPollingSource, ServerHandle) {
        let mut module = RpcModule::new(());
        module.register_method("debug_getRawBlock", move |_, _, _| answer.clone()).unwrap();
        let server = Server::builder().build("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", server.local_addr().unwrap()).parse().unwrap();
        (RpcPollingSource::new(Arc::new(RootProvider::new_http(url))), server.start(module))
    }

    #[tokio::test]
    async fn reads_the_raw_transactions_of_the_block() {
        let txs = transactions();
        let header = header(7, &txs);
        let (source, _server) = serve(Ok(block_rlp(&encoded(&header), &txs))).await;

        let block = source.block_by_number(7).await.unwrap();

        assert_eq!(block.header, header);
        assert_eq!(block.body.transactions, txs);
    }

    #[tokio::test]
    async fn refuses_transactions_the_header_does_not_commit_to() {
        let txs = transactions();
        let mut served = txs.clone();
        served.swap(1, 2);
        let (source, _server) = serve(Ok(block_rlp(&encoded(&header(7, &txs)), &served))).await;

        let error = source.block_by_number(7).await.unwrap_err();

        assert!(
            matches!(&error, SourceError::Provider(m) if m.contains("transactions root")),
            "{error:?}"
        );
    }

    /// A header with a field the decoder does not know is refused: alloy's header decoder
    /// rejects it. Every optional field the decoder knows is set, so the extra one cannot be
    /// read as one of them.
    #[tokio::test]
    async fn refuses_a_header_with_an_unknown_field() {
        let txs = transactions();
        let full = Header {
            base_fee_per_gas: Some(1),
            withdrawals_root: Some(B256::repeat_byte(1)),
            blob_gas_used: Some(1),
            excess_blob_gas: Some(1),
            parent_beacon_block_root: Some(B256::repeat_byte(2)),
            requests_hash: Some(B256::repeat_byte(3)),
            block_access_list_hash: Some(B256::repeat_byte(4)),
            slot_number: Some(1),
            ..header(7, &txs)
        };
        let known = encoded(&full);
        let mut payload = known[RlpHeader::decode(&mut &known[..]).unwrap().length()..].to_vec();
        0x42_u8.encode(&mut payload);
        let mut extended = Vec::new();
        RlpHeader { list: true, payload_length: payload.len() }.encode(&mut extended);
        extended.extend_from_slice(&payload);
        let (source, _server) = serve(Ok(block_rlp(&extended, &txs))).await;

        let error = source.block_by_number(7).await.unwrap_err();

        assert!(
            matches!(&error, SourceError::Provider(m) if m.contains("malformed block RLP (header)")),
            "{error:?}"
        );
    }

    #[tokio::test]
    async fn refuses_another_block_than_the_one_asked_for() {
        let txs = transactions();
        let (source, _server) = serve(Ok(block_rlp(&encoded(&header(8, &txs)), &txs))).await;

        let error = source.block_by_number(7).await.unwrap_err();

        assert!(
            matches!(&error, SourceError::Provider(m) if m.contains("returned block 8")),
            "{error:?}"
        );
    }

    /// A block the node does not have yet is unavailable, whether the node says so like reth
    /// (error -32001) or like op-geth (empty bytes).
    #[tokio::test]
    async fn a_missing_block_is_unavailable() {
        for answer in [
            Err(ErrorObjectOwned::owned(RESOURCE_NOT_FOUND as i32, "block not found", None::<()>)),
            Ok(Bytes::new()),
        ] {
            let (source, _server) = serve(answer).await;

            let error = source.block_by_number(7).await.unwrap_err();

            assert!(matches!(error, SourceError::BlockUnavailable(7)), "{error:?}");
        }
    }

    /// Any other RPC error, such as a node without the `debug` namespace, is reported.
    #[tokio::test]
    async fn another_rpc_error_is_reported() {
        let (source, _server) =
            serve(Err(ErrorObjectOwned::owned(-32601, "method not found", None::<()>))).await;

        let error = source.block_by_number(7).await.unwrap_err();

        assert!(
            matches!(&error, SourceError::Provider(m) if m.contains("method not found")),
            "{error:?}"
        );
    }

    /// Reads the head block from a live execution client with the `debug` namespace. Run with
    /// `MANTLE_L2_RPC=<url> cargo test -p batcher-service --lib -- --ignored live_`.
    #[tokio::test]
    #[ignore = "needs an execution client with the debug namespace"]
    async fn live_reads_a_block_with_raw_transactions() {
        let url: url::Url = std::env::var("MANTLE_L2_RPC").unwrap().parse().unwrap();
        let provider = Arc::new(RootProvider::<Ethereum>::new_http(url));
        let head = provider.get_block_number().await.unwrap();
        let block =
            RpcPollingSource::new(Arc::clone(&provider)).block_by_number(head).await.unwrap();
        assert!(batcher_source::is_deposit(&block.body.transactions[0]));
        let rpc = provider.get_block_by_number(head.into()).await.unwrap().unwrap();
        assert_eq!(block.header.hash_slow(), rpc.header.hash);
        assert!(matches!(
            RpcPollingSource::new(provider).block_by_number(head + 1_000_000).await,
            Err(SourceError::BlockUnavailable(_))
        ));
    }
}
