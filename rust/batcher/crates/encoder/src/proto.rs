//! Protocol helpers Base's `base-protocol` provides and kona-protocol does not.
//!
//! Values are kona's: `ENCODED_OVERHEAD` = `kona_protocol::BASE_FRAME_LEN`, `OVERHEAD` =
//! `FRAME_OVERHEAD`, `MAX_LEN` = `MAX_FRAME_LEN`.

use alloy_rlp::{Encodable, Header};
use batcher_blobs::BlobEncoder;
use kona_protocol::{BASE_FRAME_LEN, FRAME_OVERHEAD, Frame, MAX_FRAME_LEN, SingleBatch};

/// Frame metadata bytes: channel id 16 + frame number 2 + data length 4 + `is_last` 1.
pub const ENCODED_OVERHEAD: usize = BASE_FRAME_LEN;
/// Per-frame overhead estimate used for channel sizing.
pub const OVERHEAD: usize = FRAME_OVERHEAD;
/// Largest frame payload derivation accepts.
pub const MAX_LEN: usize = MAX_FRAME_LEN;
/// Largest data payload one blob carries.
pub const BLOB_MAX_DATA_SIZE: usize = BlobEncoder::BLOB_MAX_DATA_SIZE;
/// The derivation version byte in front of the frames of a blob.
pub const BLOB_DERIVATION_PREFIX_SIZE: usize = 1;
/// Largest encoded frame that fits one blob after the version byte.
pub const MAX_BLOB_FRAME_SIZE: usize = BLOB_MAX_DATA_SIZE - BLOB_DERIVATION_PREFIX_SIZE;

/// Encoding helpers on [`Frame`] matching base-protocol's.
pub trait FrameExt {
    /// Encoded length of the frame.
    fn encoded_len(&self) -> usize;
    /// Appends the encoded frame to `out`.
    fn encode_into(&self, out: &mut Vec<u8>);
}

impl FrameExt for Frame {
    fn encoded_len(&self) -> usize {
        ENCODED_OVERHEAD + self.data.len()
    }

    fn encode_into(&self, out: &mut Vec<u8>) {
        out.extend_from_slice(&self.id);
        out.extend_from_slice(&self.number.to_be_bytes());
        out.extend_from_slice(&(self.data.len() as u32).to_be_bytes());
        out.extend_from_slice(&self.data);
        out.push(self.is_last as u8);
    }
}

/// The RLP string header that wraps a batch inside a channel (`type byte ‖ rlp(batch)`).
pub trait SingleBatchExt {
    /// Header of the RLP byte string holding `0x00 ‖ rlp(self)`.
    fn rlp_header(&self) -> Header;
}

impl SingleBatchExt for SingleBatch {
    fn rlp_header(&self) -> Header {
        Header { list: false, payload_length: 1 + self.length() }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use alloy_primitives::{B256, Bytes};
    use kona_genesis::RollupConfig;
    use kona_protocol::{Batch, BatchReader};

    #[test]
    fn encode_into_matches_kona_encode() {
        let frame = Frame::new([7u8; 16], 3, vec![1, 2, 3, 4, 5], true);
        let mut out = Vec::new();
        frame.encode_into(&mut out);
        assert_eq!(out, frame.encode());
        assert_eq!(frame.encoded_len(), out.len());
    }

    #[test]
    fn constants_match_kona() {
        assert_eq!(ENCODED_OVERHEAD, 23);
        assert_eq!(OVERHEAD, 200);
        assert_eq!(MAX_LEN, 1_000_000);
        assert_eq!(BLOB_MAX_DATA_SIZE, 130_044);
        assert_eq!(MAX_BLOB_FRAME_SIZE, 130_043);
    }

    fn mantle_cfg(arsia_time: u64) -> RollupConfig {
        let mut cfg = RollupConfig::default();
        cfg.mantle_hardforks.mantle_arsia_time = Some(arsia_time);
        cfg
    }

    /// `0x01 ‖ brotli(rlp_string(0x00 ‖ rlp(batch)))` — one channel holding one batch.
    fn channel_with(batch: &SingleBatch) -> Vec<u8> {
        let mut entry = Vec::new();
        batch.rlp_header().encode(&mut entry);
        entry.push(0x00); // SINGLE_BATCH_TYPE
        batch.encode(&mut entry);
        let mut w = brotli::CompressorWriter::new(Vec::new(), 4096, 9, 22);
        std::io::Write::write_all(&mut w, &entry).unwrap();
        let mut channel = vec![BatchReader::CHANNEL_VERSION_BROTLI];
        channel.extend(w.into_inner());
        channel
    }

    fn sample_batch() -> SingleBatch {
        SingleBatch {
            parent_hash: B256::repeat_byte(1),
            epoch_num: 9,
            epoch_hash: B256::repeat_byte(2),
            timestamp: 1_000,
            transactions: vec![Bytes::from_static(&[0x02, 0xaa, 0xbb])],
        }
    }

    /// A channel entry built with `rlp_header` is read back by kona's `BatchReader` unchanged.
    /// kona accepts brotli only when Fjord is active at the L1 origin
    /// (`batch/reader.rs` `next_batch`); on Mantle Fjord == Arsia.
    #[test]
    fn rlp_header_wrapping_is_read_by_kona_batch_reader() {
        let batch = sample_batch();
        let mut reader = BatchReader::new(channel_with(&batch), 100_000_000, 0);
        assert_eq!(reader.next_batch(&mantle_cfg(0)), Some(Batch::Single(batch)));
    }

    /// Negative control: the same bytes are refused when Arsia (Fjord) is not yet active, which
    /// shows the test above really exercises kona's decoder.
    #[test]
    fn brotli_channel_is_refused_before_arsia() {
        let mut reader = BatchReader::new(channel_with(&sample_batch()), 100_000_000, 0);
        assert_eq!(reader.next_batch(&mantle_cfg(10)), None);
    }

    /// Negative control: without the outer RLP string header (what `Batch::encode` alone gives)
    /// kona reads nothing.
    #[test]
    fn missing_rlp_header_is_not_read() {
        let batch = sample_batch();
        let mut entry = vec![0x00];
        batch.encode(&mut entry);
        let mut w = brotli::CompressorWriter::new(Vec::new(), 4096, 9, 22);
        std::io::Write::write_all(&mut w, &entry).unwrap();
        let mut channel = vec![BatchReader::CHANNEL_VERSION_BROTLI];
        channel.extend(w.into_inner());
        let mut reader = BatchReader::new(channel, 100_000_000, 0);
        assert_ne!(reader.next_batch(&mantle_cfg(0)), Some(Batch::Single(batch)));
    }
}
