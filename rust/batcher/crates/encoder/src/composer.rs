//! Block-to-batch composition.

use alloy_eips::eip2718::Decodable2718;
use batcher_source::{L2Block, is_deposit};
use kona_protocol::{L1BlockInfoTx, SingleBatch};
use op_alloy_consensus::TxDeposit;

/// Errors returned by [`BatchComposer::block_to_single_batch`].
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum BatchComposeError {
    /// Block has no transactions.
    #[error("block has no transactions")]
    EmptyBlock,
    /// The first transaction is not a deposit.
    #[error("first transaction is not a deposit")]
    NotDepositTx,
    /// Failed to decode the L1 info deposit or its calldata.
    #[error("failed to decode L1 info deposit calldata")]
    L1InfoDecode,
}

/// Converts L2 blocks into [`SingleBatch`]es.
#[derive(Debug)]
pub struct BatchComposer;

impl BatchComposer {
    /// Convert an L2 [`L2Block`] into a [`SingleBatch`].
    ///
    /// 1. The first transaction must be a deposit carrying L1 block info calldata.
    /// 2. All deposit transactions are filtered out; remaining user transactions are kept as their
    ///    EIP-2718 bytes.
    /// 3. [`SingleBatch`] fields are populated from the block header and decoded L1 block info.
    ///
    /// [MANTLE] Transactions are raw bytes (see [`L2Block`]): deposits are recognised by their
    /// `0x7E` type byte and only the first is decoded, with Mantle's `TxDeposit` (which carries
    /// the `BVM_ETH` fields) and Mantle's kona `L1BlockInfoTx` (which knows the Arsia
    /// `setL1BlockValuesArsia()` layout). Every other transaction is copied byte for byte, so a
    /// type unknown to this crate still batches correctly. A `0x7E` first transaction that does
    /// not decode is reported as [`BatchComposeError::L1InfoDecode`].
    pub fn block_to_single_batch(block: &L2Block) -> Result<SingleBatch, BatchComposeError> {
        let first = block.body.transactions.first().ok_or(BatchComposeError::EmptyBlock)?;
        if !is_deposit(first) {
            return Err(BatchComposeError::NotDepositTx);
        }
        let deposit = TxDeposit::decode_2718(&mut first.as_ref())
            .map_err(|_| BatchComposeError::L1InfoDecode)?;

        let l1_info = L1BlockInfoTx::decode_calldata(&deposit.input)
            .map_err(|_| BatchComposeError::L1InfoDecode)?;
        let epoch = l1_info.id();

        let transactions =
            block.body.transactions.iter().filter(|tx| !is_deposit(tx)).cloned().collect();

        Ok(SingleBatch {
            parent_hash: block.header.parent_hash,
            epoch_num: epoch.number,
            epoch_hash: epoch.hash,
            timestamp: block.header.timestamp,
            transactions,
        })
    }
}

#[cfg(test)]
mod tests {
    use alloy_consensus::{BlockBody, Header, SignableTransaction, TxEnvelope, TxLegacy};
    use alloy_eips::eip2718::Encodable2718;
    use alloy_primitives::{Address, B256, Bytes, Signature, U256, b256, hex};
    use kona_protocol::{L1BlockInfoBedrock, L1BlockInfoTx};
    use op_alloy_consensus::TxDeposit;
    use rstest::rstest;

    use super::{BatchComposeError, BatchComposer, L2Block};

    // [MANTLE] Base builds typed `BaseTxEnvelope`s; the block now holds their 2718 bytes.
    fn make_block(transactions: Vec<Bytes>) -> L2Block {
        L2Block {
            header: Header::default(),
            body: BlockBody { transactions, ..Default::default() },
        }
    }

    fn deposit_tx(calldata: Bytes) -> Bytes {
        TxDeposit { input: calldata, ..Default::default() }.encoded_2718().into()
    }

    fn valid_deposit_tx() -> Bytes {
        let calldata = L1BlockInfoTx::Bedrock(L1BlockInfoBedrock::default()).encode_calldata();
        deposit_tx(calldata)
    }

    fn non_deposit_tx() -> Bytes {
        let signed = TxLegacy::default().into_signed(Signature::test_signature());
        TxEnvelope::Legacy(signed).encoded_2718().into()
    }

    /// A block with no transaction, a first transaction that is not a deposit, or an L1-info
    /// deposit whose calldata does not decode cannot become a batch, each with its own error.
    #[rstest]
    #[case::empty_block(make_block(vec![]), BatchComposeError::EmptyBlock)]
    #[case::not_deposit(make_block(vec![non_deposit_tx()]), BatchComposeError::NotDepositTx)]
    #[case::bad_calldata(make_block(vec![deposit_tx(Bytes::new())]), BatchComposeError::L1InfoDecode)]
    #[case::bad_deposit_rlp(make_block(vec![Bytes::from_static(&[0x7E, 0x01])]), BatchComposeError::L1InfoDecode)]
    fn test_errors(#[case] block: L2Block, #[case] expected: BatchComposeError) {
        assert_eq!(BatchComposer::block_to_single_batch(&block).unwrap_err(), expected);
    }

    /// Deposits are left out of the batch, since derivation rebuilds them from L1.
    #[test]
    fn test_deposits_filtered() {
        let block = make_block(vec![valid_deposit_tx(), deposit_tx(Bytes::new())]);
        let batch = BatchComposer::block_to_single_batch(&block).unwrap();
        assert!(batch.transactions.is_empty());
    }

    /// User transactions go into the batch in their EIP-2718 encoding.
    #[test]
    fn test_user_txs_encoded() {
        let user_tx = non_deposit_tx();
        let expected = user_tx.clone();
        let block = make_block(vec![valid_deposit_tx(), user_tx]);
        let batch = BatchComposer::block_to_single_batch(&block).unwrap();
        assert_eq!(batch.transactions, vec![expected]);
    }

    /// The batch takes its parent hash and timestamp from the block header, and its epoch from
    /// the L1 origin the L1-info deposit names.
    #[test]
    fn test_fields_match_block() {
        let parent_hash = B256::repeat_byte(0xab);
        let timestamp = 1_234_567;
        let epoch_hash = B256::repeat_byte(0xcd);
        let info =
            L1BlockInfoBedrock::new(42, 0, 0, epoch_hash, 0, Address::ZERO, U256::ZERO, U256::ZERO);
        let mut block =
            make_block(vec![deposit_tx(L1BlockInfoTx::Bedrock(info).encode_calldata())]);
        block.header.parent_hash = parent_hash;
        block.header.timestamp = timestamp;

        let batch = BatchComposer::block_to_single_batch(&block).unwrap();

        assert_eq!(batch.parent_hash, parent_hash);
        assert_eq!(batch.timestamp, timestamp);
        assert_eq!(batch.epoch_num, 42);
        assert_eq!(batch.epoch_hash, epoch_hash);
    }

    /// [MANTLE] L1-info calldata of Mantle mainnet L2 block 0x633f157 (Arsia selector
    /// `0x49e72383`). Its L1 origin is Ethereum block 26546637, whose hash on L1 is
    /// [`MAINNET_EPOCH_HASH`].
    const MAINNET_ARSIA_CALLDATA: &str = "49e723830002943b000000000000000000000000000000006b10d48700000000019511cd0000000000000000000000000000000000000000000000000000000002f888490000000000000000000000000000000000000000000000000003d40cb6342d860efed1e710ae257eefa3a0e13acd3ea0a2109daa57db7b8997543e8ead15a2ca0000000000000000000000002f40d796917ffb642bd2e2bdd2c762a5e40fd74905f5e10000000000000000000190";
    const MAINNET_EPOCH_NUMBER: u64 = 26_546_637;
    const MAINNET_EPOCH_HASH: B256 =
        b256!("0efed1e710ae257eefa3a0e13acd3ea0a2109daa57db7b8997543e8ead15a2ca");

    /// [MANTLE] A real post-Arsia Mantle block maps to its L1 epoch, and transactions of a type
    /// no crate in this tree knows (`0x79`) pass through byte for byte.
    #[test]
    fn mantle_arsia_block_maps_to_the_mainnet_epoch_and_keeps_unknown_types() {
        let unknown_type = Bytes::from_static(&[0x79, 0xde, 0xad]);
        let legacy = non_deposit_tx();
        let mut block = make_block(vec![
            deposit_tx(hex::decode(MAINNET_ARSIA_CALLDATA).unwrap().into()),
            unknown_type.clone(),
            legacy.clone(),
        ]);
        block.header.parent_hash = B256::repeat_byte(0x11);
        block.header.timestamp = 0x6b10_d4b6;

        let batch = BatchComposer::block_to_single_batch(&block).unwrap();

        assert_eq!(batch.epoch_num, MAINNET_EPOCH_NUMBER);
        assert_eq!(batch.epoch_hash, MAINNET_EPOCH_HASH);
        assert_eq!(batch.parent_hash, B256::repeat_byte(0x11));
        assert_eq!(batch.timestamp, 0x6b10_d4b6);
        assert_eq!(batch.transactions, vec![unknown_type, legacy]);
    }
}
