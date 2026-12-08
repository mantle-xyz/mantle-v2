//! Storage layout shared by the native AA Nonce Manager and its consumers.

use alloy_primitives::{Address, B256, U256, address, b256, keccak256};

/// Nonce Manager system account.
pub const ADDRESS: Address = address!("813000000000000000000000000000000000aa01");
/// ERC-7201 root for the `mantle.nonce_manager` namespace.
pub const LANE_ROOT: B256 =
    b256!("99a72b64a134e6bb6cf873b7455f2b4c29c964e31b02783c4ce80da4aeaf2800");
/// Mapping from replay identifiers to expiration times.
pub const SEEN_ROOT: B256 =
    b256!("99a72b64a134e6bb6cf873b7455f2b4c29c964e31b02783c4ce80da4aeaf2801");
/// Mapping from ring indices to replay identifiers.
pub const RING_ROOT: B256 =
    b256!("99a72b64a134e6bb6cf873b7455f2b4c29c964e31b02783c4ce80da4aeaf2802");
/// Storage word containing the next insertion index.
pub const POINTER_SLOT: B256 =
    b256!("99a72b64a134e6bb6cf873b7455f2b4c29c964e31b02783c4ce80da4aeaf2803");
/// Number of entries in the replay ring.
pub const RING_CAPACITY: u64 = 60_000;

fn mapping_slot(key: B256, root: B256) -> B256 {
    let mut input = [0u8; 64];
    input[..32].copy_from_slice(key.as_slice());
    input[32..].copy_from_slice(root.as_slice());
    keccak256(input)
}

/// Sequence word for a sender and full-width lane key.
pub fn nonce_slot(sender: Address, key: U256) -> B256 {
    mapping_slot(key.into(), mapping_slot(sender.into_word(), LANE_ROOT))
}

/// Expiration word for a nonce-free transaction's replay identifier.
pub fn seen_slot(replay_id: B256) -> B256 {
    mapping_slot(replay_id, SEEN_ROOT)
}

/// Ring entry at a given insertion index.
pub fn ring_slot(index: u64) -> B256 {
    mapping_slot(U256::from(index).into(), RING_ROOT)
}
