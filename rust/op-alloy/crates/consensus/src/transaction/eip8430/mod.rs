//! Mantle native AA transactions (EIP-8430).

#[cfg(feature = "arbitrary")]
mod arbitrary;
mod body;
mod fields;
mod gas;
pub mod nonce_manager;
mod signed;
mod validation;

pub use body::TxEip8430;
pub use fields::{AccountChange, BoundedList, Call, NamedPayer, Payer};
#[cfg(feature = "serde")]
pub(crate) use signed::serialize_envelope;
#[cfg(feature = "k256")]
pub use signed::{AuthorizationError, AuthorizedEip8430};
pub use signed::{PaymentMode, SignedEip8430, SingleSignatureError};

pub use gas::IntrinsicGas;
pub use validation::{NonceMode, PoolFeeError, ProtocolError, classify_nonce};

/// EIP-2718 type byte for a native AA transaction.
pub const EIP8430_TX_TYPE_ID: u8 = 0x79;
