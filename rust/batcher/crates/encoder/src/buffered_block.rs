//! An L2 block buffered by the encoder with its estimated DA size.

use batcher_source::{L2Block, is_deposit};
use op_alloy_flz::tx_estimated_size_fjord_bytes;

/// An L2 block queued for encoding, with the DA bytes it is estimated to cost once compressed.
///
/// The estimate is the Fjord `FastLZ` size of each non-deposit transaction plus a fixed batch
/// overhead, the same unit the block builders apply DA limits in. It is computed once on entry
/// because the throttle reads the backlog on every driver iteration.
///
/// [MANTLE] Transactions are raw EIP-2718 bytes, which is exactly what Base estimated from
/// `encoded_2718()`. `op_alloy_flz::tx_estimated_size_fjord_bytes` has the same body as Base's
/// `base_common_flz` function.
#[derive(Debug, Clone)]
pub struct BufferedBlock {
    block: L2Block,
    estimated_da_bytes: u64,
}

impl BufferedBlock {
    /// Estimated DA bytes of the batch metadata that wraps a block's transactions.
    pub const BATCH_OVERHEAD_BYTES: u64 = 70;

    /// Buffers `block` and estimates its DA size.
    pub fn new(block: L2Block) -> Self {
        let transactions: u64 = block
            .body
            .transactions
            .iter()
            .filter(|tx| !is_deposit(tx))
            .map(|tx| tx_estimated_size_fjord_bytes(tx))
            .sum();
        Self { block, estimated_da_bytes: Self::BATCH_OVERHEAD_BYTES + transactions }
    }

    /// Returns the buffered block.
    pub const fn block(&self) -> &L2Block {
        &self.block
    }

    /// Returns the estimated DA bytes of the block once compressed.
    pub const fn estimated_da_bytes(&self) -> u64 {
        self.estimated_da_bytes
    }
}

#[cfg(test)]
mod tests {
    use alloy_consensus::{BlockBody, SignableTransaction, TxEnvelope, TxLegacy};
    use alloy_eips::eip2718::Encodable2718;
    use alloy_primitives::{Bytes, Signature};
    use op_alloy_consensus::TxDeposit;

    use super::*;

    // [MANTLE] Base builds typed `BaseTxEnvelope`s; the block now holds their 2718 bytes.
    fn user_tx(input: Vec<u8>) -> Bytes {
        TxEnvelope::Legacy(
            TxLegacy { input: Bytes::from(input), ..Default::default() }
                .into_signed(Signature::test_signature()),
        )
        .encoded_2718()
        .into()
    }

    fn block(transactions: Vec<Bytes>) -> L2Block {
        L2Block {
            header: Default::default(),
            body: BlockBody { transactions, ..Default::default() },
        }
    }

    #[test]
    fn estimate_is_the_fjord_size_of_user_transactions_plus_batch_overhead() {
        let deposit: Bytes =
            TxDeposit { input: Bytes::from(vec![0xab; 4_096]), ..Default::default() }
                .encoded_2718()
                .into();
        let user = user_tx((0..=u8::MAX).cycle().take(4_096).collect());
        let user_estimate = tx_estimated_size_fjord_bytes(&user);

        let buffered = BufferedBlock::new(block(vec![deposit, user]));

        assert_eq!(
            buffered.estimated_da_bytes(),
            BufferedBlock::BATCH_OVERHEAD_BYTES + user_estimate
        );
    }

    #[test]
    fn compressible_transactions_count_their_compressed_size_not_their_raw_size() {
        let transactions: Vec<_> = (0..20).map(|_| user_tx(vec![0; 100_000])).collect();
        let raw_bytes: u64 = transactions.iter().map(|tx| tx.len() as u64).sum();

        let buffered = BufferedBlock::new(block(transactions));

        assert!(
            buffered.estimated_da_bytes() < raw_bytes / 50,
            "estimated {} DA bytes for {raw_bytes} raw bytes",
            buffered.estimated_da_bytes()
        );
    }
}
