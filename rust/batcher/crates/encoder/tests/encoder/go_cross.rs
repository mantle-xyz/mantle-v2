//! [MANTLE] Cross-check with Mantle's Go op-node. Blob and calldata transactions the encoder
//! emits must derive in Go, through the same data-source path a Mantle op-node takes on the
//! proof-of-concept chain, to exactly the batches the encoder was given. See
//! `rust/batcher/tools/gen-vectors` (`decode`) for the Go side.
//!
//! Ignored by default because it needs the Go toolchain; run with
//! `cargo test -p batcher-encoder --all-features --test encoder go_cross -- --ignored`.

use std::{collections::HashSet, path::Path, process::Command};

use alloy_primitives::{B256, Bytes};
use batcher_encoder::{
    BatchPipeline, BatchSubmission, BlobPayload, DaType, EncoderConfig, FrameEncoder, StepResult,
    SubmissionPayload,
};
use rstest::rstest;

use crate::common::{BlockFixture, EncoderFixture};

#[derive(Debug, serde::Deserialize)]
struct GoBatch {
    channel: usize,
    parent_hash: B256,
    epoch_num: u64,
    epoch_hash: B256,
    timestamp: u64,
    txs: Vec<Bytes>,
}

/// The wire shape a case must produce, so a case cannot pass without exercising what it names.
#[derive(Debug, Clone, Copy)]
enum Shape {
    /// One transaction with one blob.
    SingleBlob,
    /// Some blob carries frames of more than one channel, which Go's op-batcher never emits.
    ChannelsShareABlob,
    /// Several transactions, so Go opens more than one L1 block: the first through
    /// `MantleBlobDataSource` and its fallback, the rest through the standard `BlobDataSource`.
    ManyTransactions,
    /// Some transaction carries several blobs, which `MantleBlobDataSource` first joins and tries
    /// to read in Mantle's pre-Arsia RLP format.
    MultiBlobTransaction,
    /// Some L1 block includes several batcher transactions, each with several blobs, as with
    /// `max_pending_transactions` above one.
    TransactionsShareAnL1Block,
    /// Calldata transactions only, several of them.
    CalldataOnly,
    /// DA type `auto`: some channel goes out partly as calldata and partly as blobs.
    ChannelSplitAcrossDaTypes,
}

/// The DA type preference before each submission: none, or alternating calldata and blobs.
#[derive(Debug, Clone, Copy)]
enum Preferences {
    None,
    Alternate,
}

/// Encodes `blocks` and drains the submissions, setting the DA type preference before each.
fn encode(
    fixture: &EncoderFixture,
    blocks: Vec<alloy_consensus::Block<Bytes>>,
    preferences: Preferences,
) -> Vec<BatchSubmission> {
    let mut encoder = fixture.encoder();
    for block in blocks {
        encoder.add_block(block).expect("the fixture chain links");
    }
    while !matches!(encoder.step().expect("encodes"), StepResult::Idle) {}
    encoder.flush().expect("flushes");
    let mut submissions = Vec::new();
    loop {
        let preference = match preferences {
            Preferences::None => None,
            Preferences::Alternate if submissions.len() % 3 == 2 => Some(DaType::Blob),
            Preferences::Alternate => Some(DaType::Calldata),
        };
        encoder.set_da_preference(preference);
        let Some(submission) = encoder.next_submission() else { break };
        submissions.push(submission);
    }
    submissions
}

#[rstest]
#[case::single_blob(EncoderConfig::default(), 12, 4_000, 1, Shape::SingleBlob, Preferences::None)]
// A target of one byte closes every channel on its first block, and the channels pack together.
#[case::channels_share_a_blob(
    EncoderConfig { compressed_size_target: Some(1), ..EncoderConfig::default() },
    6,
    1_000,
    1,
    Shape::ChannelsShareABlob,
    Preferences::None
)]
#[case::many_transactions(
    EncoderConfig { max_blobs_per_tx: 1, ..EncoderConfig::default() },
    3,
    200_000,
    1,
    Shape::ManyTransactions,
    Preferences::None
)]
#[case::multi_blob_transaction(
    EncoderConfig::default(),
    3,
    200_000,
    1,
    Shape::MultiBlobTransaction,
    Preferences::None
)]
#[case::transactions_share_an_l1_block(
    EncoderConfig { max_blobs_per_tx: 2, ..EncoderConfig::default() },
    3,
    200_000,
    2,
    Shape::TransactionsShareAnL1Block,
    Preferences::None
)]
// Calldata frames of the Go batcher's default size, two transactions per L1 block.
#[case::calldata_only(
    EncoderConfig {
        da_type: DaType::Calldata,
        max_frame_size: 119_999,
        ..EncoderConfig::default()
    },
    3,
    100_000,
    2,
    Shape::CalldataOnly,
    Preferences::None
)]
// DA type `auto` as the CLI configures it, alternating calldata, calldata, blobs.
#[case::auto_split_channel(
    EncoderConfig {
        max_calldata_frame_size: Some(119_999),
        max_blobs_per_tx: 1,
        ..EncoderConfig::default()
    },
    4,
    150_000,
    2,
    Shape::ChannelSplitAcrossDaTypes,
    Preferences::Alternate
)]
#[ignore = "needs the Go toolchain; run with --ignored"]
fn go_op_node_derives_rust_blobs(
    #[case] config: EncoderConfig,
    #[case] block_count: u64,
    #[case] payload_len: usize,
    #[case] txs_per_l1_block: usize,
    #[case] shape: Shape,
    #[case] preferences: Preferences,
) {
    let fixture = EncoderFixture::new(config);
    let blocks = BlockFixture::chain(block_count, payload_len);
    let expected = BlockFixture::batches(&blocks);
    let submissions = encode(&fixture, blocks, preferences);

    let dir = tempfile::tempdir().expect("temp dir");
    let mut blob_count = 0;
    let mut shared_blob = false;
    let mut max_blobs_in_a_tx = 0;
    let (mut calldata_channels, mut blob_channels) = (HashSet::new(), HashSet::new());
    for (tx, submission) in submissions.iter().enumerate() {
        let l1_block = tx / txs_per_l1_block;
        let blobs = match submission.payload() {
            SubmissionPayload::Blobs(blobs) => blobs,
            SubmissionPayload::Calldata(frame) => {
                calldata_channels.insert(frame.id);
                let calldata = FrameEncoder::to_calldata(frame);
                std::fs::write(
                    dir.path().join(format!("{l1_block:04}_{tx:04}.calldata")),
                    calldata,
                )
                .expect("write calldata");
                continue;
            }
        };
        max_blobs_in_a_tx = max_blobs_in_a_tx.max(blobs.len());
        blob_channels.extend(blobs.iter().flat_map(|blob| blob.frames().iter().map(|f| f.id)));
        for (index, blob) in blobs.iter().enumerate() {
            let mut ids: Vec<_> = blob.frames().iter().map(|frame| frame.id).collect();
            ids.dedup();
            shared_blob |= ids.len() > 1;
            let encoded = FrameEncoder::to_blob(BlobPayload::frames(blob)).expect("fits a blob");
            std::fs::write(
                dir.path().join(format!("{l1_block:04}_{tx:04}_{index:02}.blob")),
                encoded.as_slice(),
            )
            .expect("write blob");
            blob_count += 1;
        }
    }
    match shape {
        Shape::SingleBlob => assert_eq!((submissions.len(), blob_count), (1, 1)),
        Shape::ChannelsShareABlob => assert!(shared_blob, "no blob carries two channels"),
        Shape::ManyTransactions => assert!(submissions.len() > 1, "only one transaction"),
        Shape::MultiBlobTransaction => assert!(max_blobs_in_a_tx > 1, "one blob per transaction"),
        Shape::TransactionsShareAnL1Block => {
            assert!(submissions.len() > txs_per_l1_block, "fewer than two L1 blocks");
            assert!(
                txs_per_l1_block > 1 && max_blobs_in_a_tx > 1,
                "no shared block of multi-blob txs"
            );
        }
        Shape::CalldataOnly => {
            assert_eq!(blob_count, 0, "a blob in a calldata run");
            assert!(submissions.len() > txs_per_l1_block, "fewer than two L1 blocks");
        }
        Shape::ChannelSplitAcrossDaTypes => assert!(
            !calldata_channels.is_disjoint(&blob_channels),
            "no channel went out both as calldata and as blobs"
        ),
    }

    let repo = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../../..");
    let out = Command::new("go")
        .current_dir(&repo)
        .args(["run", "./rust/batcher/tools/gen-vectors", "decode"])
        .arg(dir.path())
        .output()
        .expect("run go");
    assert!(
        out.status.success(),
        "Go derivation failed:\n{}",
        String::from_utf8_lossy(&out.stderr)
    );
    if std::env::var_os("GEN_VECTORS_DEBUG").is_some() {
        eprintln!("{}", String::from_utf8_lossy(&out.stderr));
    }
    let derived: Vec<GoBatch> = String::from_utf8(out.stdout)
        .expect("utf-8")
        .lines()
        .map(|line| serde_json::from_str(line).expect("Go batch JSON"))
        .collect();

    assert_eq!(derived.len(), expected.len(), "Go derived a different number of batches");
    for (got, want) in derived.iter().zip(&expected) {
        assert_eq!(got.parent_hash, want.parent_hash);
        assert_eq!(got.epoch_num, want.epoch_num);
        assert_eq!(got.epoch_hash, want.epoch_hash);
        assert_eq!(got.timestamp, want.timestamp);
        assert_eq!(got.txs, want.transactions);
    }
    let channels = derived.last().map_or(0, |batch| batch.channel + 1);
    assert_eq!(
        channels,
        fixture.derive(&submissions).len(),
        "Go and kona split channels differently"
    );
}
