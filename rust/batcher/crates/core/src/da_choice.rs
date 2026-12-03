//! [MANTLE] DA type `auto`: picks blobs or calldata for the next submissions from L1 prices.
//!
//! Ported from Go op-batcher `DynamicEthChannelConfig.ChannelConfig`
//! (`op-batcher/batcher/channel_config_provider.go`): the cost of one full calldata transaction
//! and of one full blob transaction are compared per byte of channel data. One difference: the
//! blob transaction's priority fee is the one the transaction manager pays
//! (`BlobFeePolicy`: a priority fee per blob times the blob count), where Go assumed the L1
//! node's suggested tip for both transaction kinds.

use batcher_encoder::DaType;

/// Intrinsic gas of a transaction.
pub const TX_GAS: u128 = 21_000;

/// Blob gas of one blob (EIP-4844).
pub const BLOB_GAS_PER_BLOB: u128 = 131_072;

/// Channel data bytes one blob carries: [`BLOB_GAS_PER_BLOB`] minus the bytes the blob encoding
/// spends on field elements (Go `eth.MaxBlobDataSize`).
pub const BLOB_DATA_BYTES: u128 = 130_044;

/// L1 prices the choice is made from, in wei.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct L1Prices {
    /// Base fee of the latest L1 block.
    pub base_fee: u128,
    /// Priority fee per gas of a calldata transaction.
    pub tip_cap: u128,
    /// Priority fee per gas of a blob transaction carrying `blobs_per_tx` blobs.
    pub blob_tip_cap: u128,
    /// Blob base fee of the latest L1 block.
    pub blob_base_fee: u128,
    /// Whether the L1 block has EIP-7685 requests (Prague), so calldata is priced at the
    /// EIP-7623 floor.
    pub l1_pectra: bool,
}

/// The size of a full submission of either kind.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct DaSubmissionSize {
    /// Bytes of one calldata transaction: a frame plus the derivation version byte.
    pub calldata_bytes: u128,
    /// Blobs of one blob transaction.
    pub blobs: u128,
}

/// The costs a choice was made from, for logs.
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct DaChoice {
    /// The cheaper DA type per byte.
    pub da_type: DaType,
    /// Total cost of one full calldata transaction, in wei.
    pub calldata_cost: u128,
    /// Total cost of one full blob transaction, in wei.
    pub blob_cost: u128,
    /// Blob cost per byte over calldata cost per byte.
    pub cost_ratio: f64,
}

/// Cost of one calldata transaction of `calldata_bytes` bytes, every byte counted as non-zero
/// (compressed channel data has few zero bytes): 4 tokens per byte, 4 gas per token, or the
/// EIP-7623 floor of 10 gas per token after Pectra.
pub const fn calldata_tx_cost(
    calldata_bytes: u128,
    base_fee: u128,
    tip_cap: u128,
    l1_pectra: bool,
) -> u128 {
    const STANDARD_TOKEN_COST: u128 = 4;
    const TOTAL_COST_FLOOR_PER_TOKEN: u128 = 10;
    let tokens = calldata_bytes.saturating_mul(4);
    let per_token = if l1_pectra { TOTAL_COST_FLOOR_PER_TOKEN } else { STANDARD_TOKEN_COST };
    let gas = TX_GAS.saturating_add(tokens.saturating_mul(per_token));
    gas.saturating_mul(base_fee.saturating_add(tip_cap))
}

/// Cost of one blob transaction with `blobs` blobs and no execution gas beyond the intrinsic.
pub const fn blob_tx_cost(
    blobs: u128,
    base_fee: u128,
    blob_tip_cap: u128,
    blob_base_fee: u128,
) -> u128 {
    let execution = TX_GAS.saturating_mul(base_fee.saturating_add(blob_tip_cap));
    let blob = BLOB_GAS_PER_BLOB.saturating_mul(blobs).saturating_mul(blob_base_fee);
    execution.saturating_add(blob)
}

/// Picks the DA type whose full transaction costs less per byte of channel data: calldata when
/// `blob_cost / blob_bytes > calldata_cost / calldata_bytes`, blobs otherwise (ties to blobs,
/// as Go).
pub fn choose_da(prices: L1Prices, size: DaSubmissionSize) -> DaChoice {
    let calldata_cost =
        calldata_tx_cost(size.calldata_bytes, prices.base_fee, prices.tip_cap, prices.l1_pectra);
    let blob_cost =
        blob_tx_cost(size.blobs, prices.base_fee, prices.blob_tip_cap, prices.blob_base_fee);
    let blob_bytes = BLOB_DATA_BYTES.saturating_mul(size.blobs);

    let blob_side = blob_cost.saturating_mul(size.calldata_bytes);
    let calldata_side = calldata_cost.saturating_mul(blob_bytes);
    let da_type = if blob_side > calldata_side { DaType::Calldata } else { DaType::Blob };
    let cost_ratio =
        if calldata_side == 0 { f64::INFINITY } else { blob_side as f64 / calldata_side as f64 };
    DaChoice { da_type, calldata_cost, blob_cost, cost_ratio }
}

#[cfg(test)]
mod tests {
    use rstest::rstest;

    use super::*;

    /// Go `TestComputeSingleCalldataTxCost`: Go passes 120 000 tokens, i.e. 30 000 bytes.
    #[test]
    fn calldata_cost_matches_go() {
        assert_eq!(calldata_tx_cost(30_000, 1, 1, false), 1_002_000);
        assert_eq!(calldata_tx_cost(30_000, 1, 1, true), 2_442_000);
    }

    /// Go `TestComputeSingleBlobTxCost`.
    #[test]
    fn blob_cost_matches_go() {
        assert_eq!(blob_tx_cost(5, 1, 1, 32), 21_013_520);
    }

    /// Go `TestDynamicEthChannelConfig_ChannelConfig`: a calldata frame of 119 999 bytes (so
    /// 120 000 bytes per transaction) against 3 blobs, at a tip of 1000 and a base fee of 10^6.
    /// Go prices the blob transaction at the same tip, so `blob_tip_cap` is `tip_cap` here.
    #[rstest]
    #[case::much_cheaper_blobs(1, false, DaType::Blob)]
    #[case::close_cheaper_blobs(16_000_000, false, DaType::Blob)]
    #[case::close_cheaper_calldata(16_100_000, false, DaType::Calldata)]
    #[case::much_cheaper_calldata(1_000_000_000, false, DaType::Calldata)]
    #[case::much_cheaper_blobs_l1_pectra(1, true, DaType::Blob)]
    #[case::close_cheaper_blobs_l1_pectra(39_800_000, true, DaType::Blob)]
    #[case::close_cheaper_calldata_l1_pectra(39_900_000, true, DaType::Calldata)]
    #[case::much_cheaper_calldata_l1_pectra(1_000_000_000, true, DaType::Calldata)]
    fn choice_matches_go(
        #[case] blob_base_fee: u128,
        #[case] l1_pectra: bool,
        #[case] want: DaType,
    ) {
        let prices = L1Prices {
            base_fee: 1_000_000,
            tip_cap: 1_000,
            blob_tip_cap: 1_000,
            blob_base_fee,
            l1_pectra,
        };
        let size = DaSubmissionSize { calldata_bytes: 120_000, blobs: 3 };

        assert_eq!(choose_da(prices, size).da_type, want);
    }

    /// [MANTLE] The blob transaction's own priority fee counts: at the blob base fee where Go
    /// picks blobs, a blob priority fee per gas a thousand times the calldata tip makes calldata
    /// cheaper.
    #[test]
    fn a_higher_blob_priority_fee_can_make_calldata_cheaper() {
        let size = DaSubmissionSize { calldata_bytes: 120_000, blobs: 3 };
        let prices = L1Prices {
            base_fee: 1_000_000,
            tip_cap: 1_000,
            blob_tip_cap: 1_000,
            blob_base_fee: 16_000_000,
            l1_pectra: false,
        };
        assert_eq!(choose_da(prices, size).da_type, DaType::Blob);

        let pricier = L1Prices { blob_tip_cap: 1_000_000_000, ..prices };
        assert_eq!(choose_da(pricier, size).da_type, DaType::Calldata);
    }
}
