use super::{EIP8430_TX_TYPE_ID, Payer, TxEip8430};
use alloy_consensus::{Transaction, transaction::TxHashRef};
use alloy_eips::{
    Decodable2718, Encodable2718, Typed2718,
    eip2718::{Eip2718Error, Eip2718Result},
    eip2930::AccessList,
    eip7702::SignedAuthorization,
};
#[cfg(feature = "k256")]
use alloy_primitives::Address;
use alloy_primitives::{B256, Bytes, ChainId, Signature, TxKind, U256, bytes::BufMut};
use alloy_rlp::{Decodable, Encodable, Error, Header};

/// Immutable wire fields. JSON flattens the body and preserves both authentication strings.
#[derive(Clone, Debug, PartialEq, Eq, Hash)]
#[cfg_attr(feature = "serde", derive(serde::Serialize), serde(rename_all = "camelCase"))]
pub struct SignedEip8430 {
    #[cfg_attr(feature = "serde", serde(flatten))]
    tx: TxEip8430,
    sender_auth: Bytes,
    payer_auth: Bytes,
    #[cfg_attr(feature = "serde", serde(skip))]
    hash: B256,
}

/// RPC representation including the derived top-level fields used by Ethereum clients.
#[cfg(feature = "serde")]
pub(crate) fn serialize_envelope<S: serde::Serializer>(
    signed: &SignedEip8430,
    serializer: S,
) -> Result<S::Ok, S::Error> {
    #[derive(serde::Serialize)]
    struct Envelope<'a> {
        #[serde(flatten)]
        signed: &'a SignedEip8430,
        hash: B256,
        to: Option<alloy_primitives::Address>,
        value: U256,
        input: Bytes,
    }
    serde::Serialize::serialize(
        &Envelope { signed, hash: signed.hash, to: None, value: U256::ZERO, input: Bytes::new() },
        serializer,
    )
}

impl SignedEip8430 {
    /// Wraps structurally valid fields and computes the hash over the complete typed encoding.
    /// Authentication is performed separately by the caller.
    pub fn new(tx: TxEip8430, sender_auth: Bytes, payer_auth: Bytes) -> Self {
        let mut signed = Self { tx, sender_auth, payer_auth, hash: B256::ZERO };
        signed.hash = alloy_primitives::keccak256(signed.encoded_2718());
        signed
    }

    /// Creates a bare sender signature for the recovered-sender, implicit self-pay mode.
    pub fn try_from_signature(
        tx: TxEip8430,
        signature: Signature,
    ) -> Result<Self, SingleSignatureError> {
        if tx.sender.is_some() || tx.payer != Payer::SelfPay {
            return Err(SingleSignatureError);
        }
        Ok(Self::new(tx, Bytes::copy_from_slice(&signature.as_bytes()), Bytes::new()))
    }

    /// Unsigned body as committed to by both authentication fields.
    pub const fn body(&self) -> &TxEip8430 {
        &self.tx
    }

    /// Discards both authentication strings.
    pub fn into_body(self) -> TxEip8430 {
        self.tx
    }

    /// Raw sender authentication field.
    pub const fn sender_auth(&self) -> &Bytes {
        &self.sender_auth
    }

    /// Raw payer authentication field.
    pub const fn payer_auth(&self) -> &Bytes {
        &self.payer_auth
    }

    pub(crate) fn encode_signed_fields_list(&self, out: &mut dyn BufMut) {
        self.header().encode(out);
        self.tx.encode_fields(&self.tx.sender, out);
        self.sender_auth.encode(out);
        self.payer_auth.encode(out);
    }

    fn header(&self) -> Header {
        Header {
            list: true,
            payload_length: self.tx.fields_len(&self.tx.sender) +
                self.sender_auth.length() +
                self.payer_auth.length(),
        }
    }
}

/// Generic single-signature conversion was requested for an incompatible body.
#[derive(Clone, Copy, Debug, thiserror::Error, PartialEq, Eq)]
#[error("single signature requires a recovered AA sender and implicit self-pay")]
pub struct SingleSignatureError;

impl From<SignedEip8430> for TxEip8430 {
    fn from(signed: SignedEip8430) -> Self {
        signed.into_body()
    }
}

#[cfg(feature = "serde")]
impl<'de> serde::Deserialize<'de> for SignedEip8430 {
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        #[derive(serde::Deserialize)]
        #[serde(rename_all = "camelCase")]
        struct Wire {
            #[serde(flatten)]
            body: TxEip8430,
            sender_auth: Bytes,
            payer_auth: Bytes,
        }
        let wire = Wire::deserialize(deserializer)?;
        Ok(Self::new(wire.body, wire.sender_auth, wire.payer_auth))
    }
}

impl TxHashRef for SignedEip8430 {
    fn tx_hash(&self) -> &B256 {
        &self.hash
    }
}

impl Typed2718 for SignedEip8430 {
    fn ty(&self) -> u8 {
        EIP8430_TX_TYPE_ID
    }
}

impl Encodable2718 for SignedEip8430 {
    fn encode_2718_len(&self) -> usize {
        1 + self.header().length_with_payload()
    }

    fn encode_2718(&self, out: &mut dyn BufMut) {
        out.put_u8(EIP8430_TX_TYPE_ID);
        self.encode_signed_fields_list(out);
    }

    fn trie_hash(&self) -> B256 {
        self.hash
    }
}

impl Decodable2718 for SignedEip8430 {
    fn typed_decode(ty: u8, buf: &mut &[u8]) -> Eip2718Result<Self> {
        if ty != EIP8430_TX_TYPE_ID {
            return Err(Eip2718Error::UnexpectedType(ty));
        }
        let mut fields = Header::decode_bytes(buf, true)?;
        let tx = TxEip8430::decode_fields(&mut fields)?;
        let sender_auth = Bytes::decode(&mut fields)?;
        let payer_auth = Bytes::decode(&mut fields)?;
        if !fields.is_empty() {
            return Err(Error::UnexpectedLength.into());
        }
        Ok(Self::new(tx, sender_auth, payer_auth))
    }

    fn fallback_decode(_: &mut &[u8]) -> Eip2718Result<Self> {
        Err(Eip2718Error::UnexpectedType(0))
    }
}

#[cfg(feature = "k256")]
#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
/// Failure to authenticate a sender or payer under the selected wire mode.
pub enum AuthorizationError {
    /// Invalid length, authenticator prefix or unexpected implicit-payer signature.
    #[error("AA authentication does not match wire mode")]
    Format,
    /// Signature uses an invalid scalar, high s or noncanonical recovery byte.
    #[error("invalid AA signature")]
    Signature,
    /// Recovered address differs from the wire address.
    #[error("AA signature does not match the named account")]
    AddressMismatch,
}

/// Payment role determined by wire mode and the verified sender.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum PaymentMode {
    /// No payer authentication.
    ImplicitSelf,
    /// Payer recovered from the bare payer authentication.
    Open,
    /// Sender signed both domains.
    ExplicitSelf,
    /// Named third party authorized the payment.
    Sponsored,
}

/// Verified identities bound to the signed transaction that produced them.
#[cfg(feature = "k256")]
#[derive(Clone, Copy, Debug)]
pub struct AuthorizedEip8430<'a> {
    signed: &'a SignedEip8430,
    sender: Address,
    payer: Address,
    mode: PaymentMode,
}

#[cfg(feature = "k256")]
impl<'a> AuthorizedEip8430<'a> {
    /// Transaction that was authenticated.
    pub const fn signed(&self) -> &'a SignedEip8430 {
        self.signed
    }
    /// Verified sender.
    pub const fn sender(&self) -> Address {
        self.sender
    }
    /// Verified payer.
    pub const fn payer(&self) -> Address {
        self.payer
    }
    /// Whether payment was implicit, open, explicit self-pay or sponsored.
    pub const fn payment_mode(&self) -> PaymentMode {
        self.mode
    }
}

#[cfg(feature = "k256")]
impl SignedEip8430 {
    fn recover_auth(
        auth: &[u8],
        named: Option<Address>,
        digest: B256,
        check_low_s: bool,
    ) -> Result<Address, AuthorizationError> {
        let raw = if named.is_some() {
            auth.strip_prefix(Address::with_last_byte(1).as_slice())
                .ok_or(AuthorizationError::Format)?
        } else {
            auth
        };
        let raw: &[u8; 65] = raw.try_into().map_err(|_| AuthorizationError::Format)?;
        if !matches!(raw[64], 27 | 28) {
            return Err(AuthorizationError::Signature);
        }
        let signature =
            Signature::from_raw_array(raw).map_err(|_| AuthorizationError::Signature)?;
        // Validate both scalars before recovery can normalize a high s.
        signature.to_k256().map_err(|_| AuthorizationError::Signature)?;
        if check_low_s && signature.s() > alloy_consensus::crypto::SECP256K1N_HALF {
            return Err(AuthorizationError::Signature);
        }
        let address = signature
            .recover_address_from_prehash(&digest)
            .map_err(|_| AuthorizationError::Signature)?;
        if named.is_some_and(|expected| expected != address) {
            return Err(AuthorizationError::AddressMismatch);
        }
        Ok(address)
    }

    /// Recovers an optional open payer from the original simulation request's payment domain.
    pub fn recover_open_payer(
        body: &TxEip8430,
        sender: Address,
        auth: &[u8],
    ) -> Result<Address, AuthorizationError> {
        if body.payer != Payer::Open {
            return Err(AuthorizationError::Format);
        }
        Self::recover_auth(auth, None, body.payer_signature_hash(sender), true)
    }

    fn recover_sender(&self, check_low_s: bool) -> Result<Address, AuthorizationError> {
        Self::recover_auth(
            &self.sender_auth,
            self.tx.sender,
            self.tx.sender_signature_hash(),
            check_low_s,
        )
    }

    /// Resolves the payer of an already verified transaction using its recovered sender.
    pub fn resolved_payer(&self, sender: Address) -> Result<Address, AuthorizationError> {
        match self.tx.payer {
            Payer::SelfPay => Ok(sender),
            Payer::Named(named) => Ok(named.address()),
            Payer::Open => Self::recover_open_payer(&self.tx, sender, &self.payer_auth),
        }
    }

    /// Checks both signatures using their respective signing domains.
    pub fn authorize(&self) -> Result<AuthorizedEip8430<'_>, AuthorizationError> {
        let sender = self.recover_sender(true)?;
        let recover_payer = |named| {
            Self::recover_auth(&self.payer_auth, named, self.tx.payer_signature_hash(sender), true)
        };
        let (payer, mode) = match self.tx.payer {
            Payer::SelfPay => {
                if !self.payer_auth.is_empty() {
                    return Err(AuthorizationError::Format);
                }
                (sender, PaymentMode::ImplicitSelf)
            }
            Payer::Open => (recover_payer(None)?, PaymentMode::Open),
            Payer::Named(named) => {
                let payer = recover_payer(Some(named.address()))?;
                let mode = if payer == sender {
                    PaymentMode::ExplicitSelf
                } else {
                    PaymentMode::Sponsored
                };
                (payer, mode)
            }
        };
        Ok(AuthorizedEip8430 { signed: self, sender, payer, mode })
    }
}
impl Transaction for SignedEip8430 {
    fn chain_id(&self) -> Option<ChainId> {
        self.tx.chain_id()
    }

    fn nonce(&self) -> u64 {
        self.tx.nonce()
    }

    fn gas_limit(&self) -> u64 {
        self.tx.gas_limit()
    }

    fn gas_price(&self) -> Option<u128> {
        self.tx.gas_price()
    }

    fn max_fee_per_gas(&self) -> u128 {
        self.tx.max_fee_per_gas()
    }

    fn max_priority_fee_per_gas(&self) -> Option<u128> {
        self.tx.max_priority_fee_per_gas()
    }

    fn max_fee_per_blob_gas(&self) -> Option<u128> {
        self.tx.max_fee_per_blob_gas()
    }

    fn priority_fee_or_price(&self) -> u128 {
        self.tx.priority_fee_or_price()
    }

    fn effective_gas_price(&self, base_fee: Option<u64>) -> u128 {
        self.tx.effective_gas_price(base_fee)
    }

    fn is_dynamic_fee(&self) -> bool {
        self.tx.is_dynamic_fee()
    }

    fn kind(&self) -> TxKind {
        self.tx.kind()
    }

    fn is_create(&self) -> bool {
        self.tx.is_create()
    }

    fn value(&self) -> U256 {
        self.tx.value()
    }

    fn input(&self) -> &Bytes {
        self.tx.input()
    }

    fn access_list(&self) -> Option<&AccessList> {
        self.tx.access_list()
    }

    fn blob_versioned_hashes(&self) -> Option<&[B256]> {
        self.tx.blob_versioned_hashes()
    }

    fn authorization_list(&self) -> Option<&[SignedAuthorization]> {
        self.tx.authorization_list()
    }
}

#[cfg(feature = "k256")]
impl alloy_consensus::transaction::SignerRecoverable for SignedEip8430 {
    fn recover_signer(&self) -> Result<Address, alloy_consensus::crypto::RecoveryError> {
        self.recover_sender(true).map_err(|_| alloy_consensus::crypto::RecoveryError::new())
    }

    fn recover_signer_unchecked(&self) -> Result<Address, alloy_consensus::crypto::RecoveryError> {
        self.recover_sender(false).map_err(|_| alloy_consensus::crypto::RecoveryError::new())
    }
}
