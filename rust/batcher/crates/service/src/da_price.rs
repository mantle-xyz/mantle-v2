//! [MANTLE] Polls L1 prices for a DA type `auto` batcher and publishes the cheaper DA type.
//!
//! Go op-batcher queries prices when a channel is about to be submitted
//! (`channel_manager.go` `TxData`). Here a background task queries them once per new L1 block,
//! so the driver loop does no I/O: it reads the latest choice when it builds a submission.

use std::time::Duration;

use alloy_eips::BlockNumberOrTag;
use alloy_provider::{Provider, RootProvider};
use batcher_core::{DaChoice, DaSubmissionSize, L1Prices, choose_da};
use batcher_encoder::DaType;
use batcher_runtime::Runtime;
use batcher_tx_manager::BlobFeePolicy;
use tokio::sync::watch;
use tracing::{debug, info, warn};

/// Polls L1 prices and publishes the cheaper DA type of the next submissions.
#[derive(derive_more::Debug)]
pub struct DaPricePoller {
    #[debug(skip)]
    provider: RootProvider,
    blob_fees: BlobFeePolicy,
    size: DaSubmissionSize,
    min_tip_cap: u128,
    min_basefee: u128,
    poll_interval: Duration,
    preference_tx: watch::Sender<Option<DaType>>,
    /// The L1 block the published choice was made at.
    last_block: Option<u64>,
}

impl DaPricePoller {
    /// Create a poller pricing submissions of `size` on `provider`'s L1, blob transactions at
    /// `blob_fees`' priority fee per blob and calldata transactions at no less than
    /// `min_tip_cap` and `min_basefee`, as the transaction manager prices them.
    pub const fn new(
        provider: RootProvider,
        blob_fees: BlobFeePolicy,
        size: DaSubmissionSize,
        min_tip_cap: u128,
        min_basefee: u128,
        poll_interval: Duration,
        preference_tx: watch::Sender<Option<DaType>>,
    ) -> Self {
        Self {
            provider,
            blob_fees,
            size,
            min_tip_cap,
            min_basefee,
            poll_interval,
            preference_tx,
            last_block: None,
        }
    }

    /// Poll until `runtime` is cancelled or the receiver closes. A failed query keeps the last
    /// published choice, as Go keeps its last config.
    pub async fn run<R: Runtime>(mut self, runtime: R) {
        loop {
            // A closed receiver is noticed while waiting for the next poll below.
            let result = tokio::select! {
                biased;
                _ = runtime.cancelled() => break,
                result = self.poll() => result,
            };
            if let Err(error) = result {
                warn!(error = %error, "failed to query L1 prices, keeping the last DA type");
            }

            tokio::select! {
                biased;
                _ = runtime.cancelled() => break,
                _ = self.preference_tx.closed() => break,
                _ = runtime.sleep(self.poll_interval) => {}
            }
        }
    }

    /// Queries the prices of a new L1 block and publishes the choice they give.
    async fn poll(&mut self) -> eyre::Result<()> {
        let block = self
            .provider
            .get_block_by_number(BlockNumberOrTag::Latest)
            .await?
            .ok_or_else(|| eyre::eyre!("no latest L1 block"))?;
        let number = block.header.number;
        if self.last_block == Some(number) {
            return Ok(());
        }
        let base_fee = u128::from(
            block.header.base_fee_per_gas.ok_or_else(|| eyre::eyre!("L1 block has no base fee"))?,
        );
        // EIP-7685 requests mark Prague, as Go checks (`driver.go` `l1Tip`).
        let l1_pectra = block.header.requests_hash.is_some();
        let (tip_cap, blob_base_fee) = tokio::try_join!(
            self.provider.get_max_priority_fee_per_gas(),
            self.provider.get_blob_base_fee(),
        )?;

        let prices = L1Prices {
            base_fee: base_fee.max(self.min_basefee),
            tip_cap: tip_cap.max(self.min_tip_cap),
            blob_tip_cap: self
                .blob_fees
                .max_priority_fee_per_gas_per_blob()
                .saturating_mul(self.size.blobs),
            blob_base_fee,
            l1_pectra,
        };
        let choice = choose_da(prices, self.size);
        self.publish(number, prices, choice);
        Ok(())
    }

    fn publish(&mut self, l1_block: u64, prices: L1Prices, choice: DaChoice) {
        self.last_block = Some(l1_block);
        let changed = self.preference_tx.send_if_modified(|current| {
            let changed = *current != Some(choice.da_type);
            *current = Some(choice.da_type);
            changed
        });
        let da_type = match choice.da_type {
            DaType::Blob => "blobs",
            DaType::Calldata => "calldata",
        };
        if changed {
            info!(
                l1_block,
                da_type,
                base_fee = prices.base_fee,
                tip_cap = prices.tip_cap,
                blob_tip_cap = prices.blob_tip_cap,
                blob_base_fee = prices.blob_base_fee,
                l1_pectra = prices.l1_pectra,
                calldata_cost = choice.calldata_cost,
                blob_cost = choice.blob_cost,
                cost_ratio = choice.cost_ratio,
                "DA type changed"
            );
        } else {
            debug!(l1_block, da_type, cost_ratio = choice.cost_ratio, "DA type unchanged");
        }
    }
}

#[cfg(test)]
mod tests {
    use std::sync::{
        Arc,
        atomic::{AtomicUsize, Ordering},
    };

    use batcher_runtime::{Cancellation, TokioRuntime};
    use jsonrpsee::{
        RpcModule,
        server::{Server, ServerHandle},
    };
    use serde_json::{Value, json};

    use super::*;

    /// One blob transaction against one 120_000-byte calldata transaction.
    const SIZE: DaSubmissionSize = DaSubmissionSize { calldata_bytes: 120_000, blobs: 1 };

    /// An L1 node answering with a block of base fee 1 gwei (and EIP-7685 requests when
    /// `pectra`), a tip of 1 gwei, and the blob base fee the test sets. Counts the block reads.
    struct FakeL1 {
        url: url::Url,
        blob_base_fee: Arc<std::sync::Mutex<u128>>,
        block_number: Arc<AtomicUsize>,
        _server: ServerHandle,
    }

    impl FakeL1 {
        async fn start(pectra: bool) -> Self {
            let blob_base_fee = Arc::new(std::sync::Mutex::new(1_u128));
            let block_number = Arc::new(AtomicUsize::new(100));
            let mut module = RpcModule::new(());
            let number = Arc::clone(&block_number);
            module
                .register_method("eth_getBlockByNumber", move |_, _, _| {
                    let mut block = json!({
                        "hash": format!("{:#066x}", 1),
                        "parentHash": format!("{:#066x}", 0),
                        "sha3Uncles": format!("{:#066x}", 0),
                        "miner": format!("{:#042x}", 0),
                        "stateRoot": format!("{:#066x}", 0),
                        "transactionsRoot": format!("{:#066x}", 0),
                        "receiptsRoot": format!("{:#066x}", 0),
                        "logsBloom": format!("0x{}", "00".repeat(256)),
                        "difficulty": "0x0",
                        "number": format!("{:#x}", number.load(Ordering::SeqCst)),
                        "gasLimit": "0x0",
                        "gasUsed": "0x0",
                        "timestamp": "0x0",
                        "extraData": "0x",
                        "mixHash": format!("{:#066x}", 0),
                        "nonce": "0x0000000000000000",
                        "baseFeePerGas": "0x3b9aca00",
                        "uncles": [],
                        "transactions": [],
                    });
                    if pectra {
                        block["requestsHash"] = Value::String(format!("{:#066x}", 2));
                    }
                    block
                })
                .unwrap();
            module.register_method("eth_maxPriorityFeePerGas", |_, _, _| "0x3b9aca00").unwrap();
            let fee = Arc::clone(&blob_base_fee);
            module
                .register_method("eth_blobBaseFee", move |_, _, _| {
                    format!("{:#x}", *fee.lock().unwrap())
                })
                .unwrap();
            let server = Server::builder().build("127.0.0.1:0").await.unwrap();
            let url = format!("http://{}", server.local_addr().unwrap()).parse().unwrap();
            Self { url, blob_base_fee, block_number, _server: server.start(module) }
        }

        fn poller(&self, tx: watch::Sender<Option<DaType>>) -> DaPricePoller {
            self.poller_at(tx, BlobFeePolicy::new(1_000_000_000, 10_000_000_000, 90))
        }

        fn poller_at(
            &self,
            tx: watch::Sender<Option<DaType>>,
            blob_fees: BlobFeePolicy,
        ) -> DaPricePoller {
            DaPricePoller::new(
                RootProvider::new_http(self.url.clone()),
                blob_fees,
                SIZE,
                0,
                0,
                Duration::from_millis(10),
                tx,
            )
        }
    }

    /// Cheap blob gas gives blobs, expensive blob gas calldata: the choice follows the L1
    /// blob base fee once a new L1 block is seen.
    #[tokio::test]
    async fn publishes_the_cheaper_da_type_of_each_new_l1_block() {
        let l1 = FakeL1::start(true).await;
        let (tx, rx) = watch::channel(None);
        let mut poller = l1.poller(tx);

        poller.poll().await.unwrap();
        assert_eq!(*rx.borrow(), Some(DaType::Blob));

        *l1.blob_base_fee.lock().unwrap() = 1_000_000_000_000;
        poller.poll().await.unwrap();
        assert_eq!(*rx.borrow(), Some(DaType::Blob), "same L1 block, choice kept");

        l1.block_number.fetch_add(1, Ordering::SeqCst);
        poller.poll().await.unwrap();
        assert_eq!(*rx.borrow(), Some(DaType::Calldata));
    }

    /// Calldata is priced at the EIP-7623 floor only after Pectra: at a blob base fee where
    /// calldata is cheaper under the standard token cost, blobs are cheaper after Pectra.
    #[tokio::test]
    async fn pectra_prices_calldata_at_the_floor() {
        // At 1 gwei base fee, tip and blob priority fee, one 120_000-byte calldata transaction
        // costs (21_000 + 480_000 × m) × 2 gwei and one blob transaction 21_000 × 2 gwei +
        // 131_072 × blob base fee. Per byte (120_000 against 130_044), calldata wins above about
        // 31.8 gwei of blob base fee without Pectra (m = 4) and 79.4 gwei with it (m = 10).
        for (pectra, want) in [(false, DaType::Calldata), (true, DaType::Blob)] {
            let l1 = FakeL1::start(pectra).await;
            *l1.blob_base_fee.lock().unwrap() = 50_000_000_000;
            let (tx, rx) = watch::channel(None);
            l1.poller(tx).poll().await.unwrap();
            assert_eq!(*rx.borrow(), Some(want), "pectra {pectra}");
        }
    }

    /// The blob transaction is priced at the transaction manager's priority fee per blob, not
    /// at the L1 node's tip: at a blob base fee of 1 wei, a priority fee of 1000 gwei per blob
    /// makes one blob cost more per byte than calldata (the break-even is about 497 gwei).
    #[tokio::test]
    async fn the_blob_priority_fee_counts() {
        for (per_blob, want) in
            [(1_000_000_000, DaType::Blob), (1_000_000_000_000, DaType::Calldata)]
        {
            let l1 = FakeL1::start(true).await;
            let (tx, rx) = watch::channel(None);
            l1.poller_at(tx, BlobFeePolicy::new(per_blob, per_blob, 90)).poll().await.unwrap();
            assert_eq!(*rx.borrow(), Some(want), "{per_blob} wei per blob");
        }
    }

    /// A failed query publishes nothing and keeps running, and the task stops on cancellation.
    #[tokio::test]
    async fn a_failed_query_keeps_the_last_choice() {
        let (tx, rx) = watch::channel(Some(DaType::Calldata));
        let poller = DaPricePoller::new(
            RootProvider::new_http("http://127.0.0.1:1".parse().unwrap()),
            BlobFeePolicy::new(1, 1, 90),
            SIZE,
            0,
            0,
            Duration::from_millis(10),
            tx,
        );
        let runtime = TokioRuntime::new();
        let task = tokio::spawn(poller.run(runtime.clone()));

        tokio::time::sleep(Duration::from_millis(50)).await;
        assert_eq!(*rx.borrow(), Some(DaType::Calldata));
        runtime.cancel();
        tokio::time::timeout(Duration::from_secs(5), task).await.unwrap().unwrap();
    }
}
