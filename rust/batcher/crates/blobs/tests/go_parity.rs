//! Byte-for-byte parity of the blob encoder with Go's `op-service/eth.Blob.FromData`, the encoder
//! Mantle's Go op-batcher uses. Vectors come from `rust/batcher/tools/gen-vectors vectors`.

use alloy_primitives::{B256, keccak256};
use batcher_blobs::{BlobDecoder, BlobEncoder};

#[derive(serde::Deserialize)]
struct Vector {
    len: usize,
    blob_keccak256: B256,
}

/// Same formula as `patterned` in `tools/gen-vectors/main.go`.
fn patterned(n: usize) -> Vec<u8> {
    (0..n).map(|i| ((i * 131 + n * 7 + 13) % 251) as u8).collect()
}

#[test]
fn blob_encoder_matches_go_from_data() {
    let vectors: Vec<Vector> =
        serde_json::from_str(include_str!("../testdata/go_vectors.json")).expect("vectors parse");
    assert_eq!(vectors.len(), 10, "unexpected vector count");
    for v in &vectors {
        let data = patterned(v.len);
        let blob = BlobEncoder::encode(&data).unwrap_or_else(|e| panic!("len {}: {e}", v.len));
        assert_eq!(
            keccak256(blob.as_slice()),
            v.blob_keccak256,
            "blob for len {} differs from Go's FromData",
            v.len
        );
        let back =
            BlobDecoder::decode(&blob).unwrap_or_else(|e| panic!("len {} decode: {e}", v.len));
        assert_eq!(back.as_ref(), data.as_slice(), "len {} round trip", v.len);
    }
}
