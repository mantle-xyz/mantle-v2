//! Round trip through the flush path. Derivation reads back the batches of the blocks the
//! encoder was given, in order, whatever the wire shape the encoder config produces, and a
//! transaction of an unknown type comes out byte-identical.

use alloy_primitives::{B256, Bytes};
use batcher_encoder::{BatchPipeline, BatchSubmission, DaType, EncoderConfig};
use rstest::rstest;

use crate::common::{BlockFixture, EncoderFixture};

/// The number of blocks every case encodes.
const BLOCK_COUNT: u64 = 4;

/// Derivation reads back one batch per encoded block, in order, whatever the DA type, frame
/// size and channel split. `blob_count` and `channel_count` pin the wire shape each case targets.
#[rstest]
#[case::blobs(EncoderConfig::default(), 1_000, 1, 1)]
#[case::calldata(
    EncoderConfig { da_type: DaType::Calldata, ..EncoderConfig::default() },
    1_000,
    0,
    1
)]
#[case::calldata_small_frames(
    EncoderConfig { da_type: DaType::Calldata, max_frame_size: 64, ..EncoderConfig::default() },
    1_000,
    0,
    1
)]
#[case::blobs_small_frames(
    EncoderConfig { max_frame_size: 64, ..EncoderConfig::default() },
    1_000,
    1,
    1
)]
#[case::channel_across_blobs_and_transactions(
    EncoderConfig { max_blobs_per_tx: 2, ..EncoderConfig::default() },
    200_000,
    7,
    1
)]
// A target of one byte closes every channel on its first block.
#[case::channels_packed_in_one_blob(
    EncoderConfig { compressed_size_target: Some(1), ..EncoderConfig::default() },
    1_000,
    1,
    BLOCK_COUNT as usize
)]
fn derivation_reads_back_the_encoded_blocks(
    #[case] config: EncoderConfig,
    #[case] payload_len: usize,
    #[case] blob_count: usize,
    #[case] channel_count: usize,
) {
    let fixture = EncoderFixture::new(config);
    let mut encoder = fixture.encoder();
    let blocks = BlockFixture::chain(BLOCK_COUNT, payload_len);
    for block in &blocks {
        encoder.add_block(block.clone()).expect("fixture blocks should chain from genesis");
    }

    let submissions = encoder.encode_and_drain().expect("blocks should encode");
    assert_eq!(submissions.iter().map(BatchSubmission::blob_count).sum::<usize>(), blob_count);

    let derived = fixture.derive(&submissions);
    assert_eq!(derived.len(), channel_count);
    assert_eq!(derived.concat(), BlockFixture::batches(&blocks));
}

/// [MANTLE] Replaces Base's EIP-8130 case. A transaction of a type no crate in this tree knows
/// (`0x79`, EIP-8430's type byte) reaches derivation byte-identical. The expected bytes are the
/// transaction itself, not the composer's output, so the test fails if the encoder drops or
/// alters it.
#[test]
fn derivation_reads_back_unknown_type_txs_unchanged() {
    let unknown: Bytes = [&[0x79_u8][..], &[0xa5; 300]].concat().into();

    // The fixture block's user transaction becomes the unknown one, after the L1-info deposit.
    let mut block = BlockFixture::block(B256::ZERO, 1, 0);
    block.body.transactions[1] = unknown.clone();

    let fixture = EncoderFixture::new(EncoderConfig::default());
    let mut encoder = fixture.encoder();
    encoder.add_block(block).expect("the fixture block should chain from genesis");
    let submissions = encoder.encode_and_drain().expect("the block should encode");

    let [batch] = <[_; 1]>::try_from(fixture.derive(&submissions).concat())
        .expect("derivation should read back one batch");
    assert_eq!(batch.transactions, vec![unknown]);
}
