//! [MANTLE] DA type `auto`: the DA type is chosen per submission from L1 prices, and frames are
//! cut from a channel's compressed output only when a submission is built, so one channel may go
//! out partly as blobs and partly as calldata without re-encoding. Derivation must read back the
//! blocks either way.

use std::collections::HashSet;

use batcher_encoder::{BatchPipeline, BatchSubmission, DaType, EncoderConfig, proto::FrameExt};

use crate::common::{BlockFixture, EncoderFixture, SubmissionFixture};

/// The calldata frame size of these tests: small enough that a blob-sized channel is cut into
/// several calldata frames.
const CALLDATA_FRAME_SIZE: usize = 20_000;

fn auto_config() -> EncoderConfig {
    EncoderConfig {
        max_calldata_frame_size: Some(CALLDATA_FRAME_SIZE),
        max_blobs_per_tx: 1,
        ..EncoderConfig::default()
    }
}

/// Encodes `blocks`, then drains the submissions, asking `preference_for` before each one which
/// DA type the next submission should use.
fn drain_with(
    fixture: &EncoderFixture,
    blocks: &[alloy_consensus::Block<alloy_primitives::Bytes>],
    mut preference_for: impl FnMut(usize) -> Option<DaType>,
) -> Vec<BatchSubmission> {
    let mut encoder = fixture.encoder();
    for block in blocks {
        encoder.add_block(block.clone()).expect("fixture blocks chain");
    }
    encoder.encode_and_drain_without_submissions();
    let mut submissions = Vec::new();
    loop {
        encoder.set_da_preference(preference_for(submissions.len()));
        let Some(submission) = encoder.next_submission() else { break };
        submissions.push(submission);
    }
    submissions
}

trait EncodeOnly {
    fn encode_and_drain_without_submissions(&mut self);
}

impl EncodeOnly for batcher_encoder::BatchEncoder {
    /// Steps until idle and flushes, leaving every submission to be drained by the caller.
    fn encode_and_drain_without_submissions(&mut self) {
        while !matches!(self.step().expect("encodes"), batcher_encoder::StepResult::Idle) {}
        self.flush().expect("flushes");
    }
}

/// Switching between calldata and blobs from one submission to the next, in the middle of a
/// channel, needs no re-encoding: every calldata frame stays within the calldata frame size,
/// and derivation reads back the blocks in order.
#[test]
fn switching_da_type_per_submission_derives_the_same_blocks() {
    let fixture = EncoderFixture::new(auto_config());
    let blocks = BlockFixture::chain(3, 100_000);

    // Calldata, then blobs, then calldata again, then blobs to the end.
    let submissions = drain_with(&fixture, &blocks, |n| match n {
        0..=2 | 4..=5 => Some(DaType::Calldata),
        _ => Some(DaType::Blob),
    });

    // Some channel goes out partly as calldata and partly as blobs.
    let channels_of = |da_type| -> HashSet<_> {
        submissions
            .iter()
            .filter(|s| s.da_type() == da_type)
            .flat_map(SubmissionFixture::frames)
            .map(|frame| frame.id)
            .collect()
    };
    assert!(
        !channels_of(DaType::Calldata).is_disjoint(&channels_of(DaType::Blob)),
        "no channel was split across DA types"
    );
    for submission in submissions.iter().filter(|s| s.da_type() == DaType::Calldata) {
        for frame in SubmissionFixture::frames(submission) {
            assert!(
                frame.encoded_len() <= CALLDATA_FRAME_SIZE,
                "calldata frame of {} bytes, above {CALLDATA_FRAME_SIZE}",
                frame.encoded_len()
            );
        }
    }
    assert_eq!(fixture.derive(&submissions).concat(), BlockFixture::batches(&blocks));
}

/// Without a preference, a DA type `auto` encoder submits its configured type, blobs, with
/// blob-sized frames.
#[test]
fn without_a_preference_the_configured_type_is_used() {
    let fixture = EncoderFixture::new(auto_config());
    let blocks = BlockFixture::chain(2, 100_000);

    let submissions = drain_with(&fixture, &blocks, |_| None);

    assert!(submissions.iter().all(|s| s.da_type() == DaType::Blob));
    let largest =
        submissions.iter().flat_map(SubmissionFixture::frames).map(|f| f.encoded_len()).max();
    assert!(largest.unwrap() > CALLDATA_FRAME_SIZE, "blob frames are not capped at calldata size");
    assert_eq!(fixture.derive(&submissions).concat(), BlockFixture::batches(&blocks));
}

/// Throttling forces blobs over a calldata preference.
#[test]
fn throttling_forces_blobs_over_a_calldata_preference() {
    let fixture = EncoderFixture::new(auto_config());
    let blocks = BlockFixture::chain(2, 100_000);
    let mut encoder = fixture.encoder();
    for block in &blocks {
        encoder.add_block(block.clone()).expect("fixture blocks chain");
    }
    encoder.encode_and_drain_without_submissions();
    encoder.set_da_preference(Some(DaType::Calldata));
    encoder.set_blob_override(true);

    let submissions = SubmissionFixture::drain(&mut encoder);

    assert!(!submissions.is_empty());
    assert!(submissions.iter().all(|s| s.da_type() == DaType::Blob));
    assert_eq!(fixture.derive(&submissions).concat(), BlockFixture::batches(&blocks));
}

/// With the CLI's `auto` configuration (calldata cap 120000 bytes), every calldata transaction
/// carries at most 120000 bytes of data, about 11 KB below geth's 131072-byte transaction pool
/// limit once signed.
#[test]
fn auto_calldata_stays_within_the_calldata_cap() {
    let fixture = EncoderFixture::new(EncoderConfig {
        max_calldata_frame_size: Some(119_999),
        ..EncoderConfig::default()
    });
    let blocks = BlockFixture::chain(4, 150_000);

    let submissions = drain_with(&fixture, &blocks, |_| Some(DaType::Calldata));

    assert!(submissions.len() > 1);
    let mut largest = 0;
    for submission in &submissions {
        let batcher_encoder::SubmissionPayload::Calldata(frame) = submission.payload() else {
            panic!("a calldata preference emitted blobs");
        };
        largest = largest.max(batcher_encoder::FrameEncoder::to_calldata(frame).len());
    }
    assert_eq!(largest, 120_000, "full frames fill the cap exactly");
    assert_eq!(fixture.derive(&submissions).concat(), BlockFixture::batches(&blocks));
}

/// A calldata frame size that cannot carry one channel byte is refused.
#[test]
fn a_calldata_frame_size_below_the_frame_overhead_is_refused() {
    let config = EncoderConfig {
        max_calldata_frame_size: Some(batcher_encoder::proto::ENCODED_OVERHEAD),
        ..EncoderConfig::default()
    };
    assert!(config.validate().is_err());
}
