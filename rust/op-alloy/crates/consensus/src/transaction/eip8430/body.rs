use super::{AccountChange, BoundedList, Call, EIP8430_TX_TYPE_ID, Payer};
use alloc::vec::Vec;
use alloy_consensus::{SignableTransaction, Transaction};
use alloy_eips::{Typed2718, eip2930::AccessList, eip7702::SignedAuthorization};
use alloy_primitives::{
    Address, B256, Bytes, ChainId, Signature, TxKind, U256, bytes::BufMut, keccak256,
};
use alloy_rlp::{Decodable, Encodable, Error, Header};

/// The thirteen signed body fields, in wire order.
#[derive(Clone, Debug, Default, PartialEq, Eq, Hash)]
#[cfg_attr(
    feature = "serde",
    derive(serde::Serialize, serde::Deserialize),
    serde(rename_all = "camelCase")
)]
pub struct TxEip8430 {
    /// EIP-155 chain ID.
    #[cfg_attr(feature = "serde", serde(with = "alloy_serde::quantity"))]
    pub chain_id: ChainId,
    /// Empty for a sender recovered from a bare signature.
    pub sender: Option<Address>,
    /// Full-width nonce lane, or `U256::MAX` for nonce-free transactions.
    pub nonce_key: U256,
    /// Sequence within the lane.
    #[cfg_attr(feature = "serde", serde(rename = "nonce", with = "alloy_serde::quantity"))]
    pub nonce_sequence: u64,
    /// Raw lower timestamp bound, as signed.
    #[cfg_attr(feature = "serde", serde(with = "alloy_serde::quantity"))]
    pub valid_after: u64,
    /// Raw upper timestamp bound, as signed.
    #[cfg_attr(feature = "serde", serde(with = "alloy_serde::quantity"))]
    pub valid_before: u64,
    /// Maximum tip per gas.
    #[cfg_attr(feature = "serde", serde(with = "alloy_serde::quantity"))]
    pub max_priority_fee_per_gas: u128,
    /// Maximum total price per gas.
    #[cfg_attr(feature = "serde", serde(with = "alloy_serde::quantity"))]
    pub max_fee_per_gas: u128,
    /// Sender's wire gas budget.
    #[cfg_attr(feature = "serde", serde(rename = "gas", with = "alloy_serde::quantity"))]
    pub gas_limit: u64,
    /// At most one delegation change.
    pub account_changes: BoundedList<AccountChange, 1>,
    /// Ordered call phases. Empty phases are preserved.
    pub calls: BoundedList<Vec<Call>, 1024>,
    /// Opaque signed metadata.
    pub metadata: Bytes,
    /// Wire payer selection.
    #[cfg_attr(feature = "serde", serde(default))]
    pub payer: Payer,
}

impl TxEip8430 {
    fn sender_bytes(sender: &Option<Address>) -> &[u8] {
        sender.as_ref().map_or(&[], |address| address.as_slice())
    }

    fn payload_len(&self) -> usize {
        self.account_changes.length() + self.calls.length() + self.metadata.length()
    }

    pub(super) fn encode_payload(&self, out: &mut dyn BufMut) {
        self.account_changes.encode(out);
        self.calls.encode(out);
        self.metadata.encode(out);
    }

    pub(super) fn fields_len(&self, sender: &Option<Address>) -> usize {
        self.chain_id.length() +
            Self::sender_bytes(sender).length() +
            self.nonce_key.length() +
            self.nonce_sequence.length() +
            self.valid_after.length() +
            self.valid_before.length() +
            self.max_priority_fee_per_gas.length() +
            self.max_fee_per_gas.length() +
            self.gas_limit.length() +
            self.payload_len() +
            self.payer.length()
    }

    pub(super) fn encode_fields(&self, sender: &Option<Address>, out: &mut dyn BufMut) {
        self.chain_id.encode(out);
        Self::sender_bytes(sender).encode(out);
        self.nonce_key.encode(out);
        self.nonce_sequence.encode(out);
        self.valid_after.encode(out);
        self.valid_before.encode(out);
        self.max_priority_fee_per_gas.encode(out);
        self.max_fee_per_gas.encode(out);
        self.gas_limit.encode(out);
        self.encode_payload(out);
        self.payer.encode(out);
    }

    pub(super) fn decode_fields(buf: &mut &[u8]) -> alloy_rlp::Result<Self> {
        let chain_id = u64::decode(buf)?;
        let sender = match Header::decode_bytes(buf, false)? {
            [] => None,
            bytes if bytes.len() == 20 => Some(Address::from_slice(bytes)),
            _ => return Err(Error::Custom("invalid AA sender")),
        };
        Ok(Self {
            chain_id,
            sender,
            nonce_key: Decodable::decode(buf)?,
            nonce_sequence: Decodable::decode(buf)?,
            valid_after: Decodable::decode(buf)?,
            valid_before: Decodable::decode(buf)?,
            max_priority_fee_per_gas: Decodable::decode(buf)?,
            max_fee_per_gas: Decodable::decode(buf)?,
            gas_limit: Decodable::decode(buf)?,
            account_changes: Decodable::decode(buf)?,
            calls: Decodable::decode(buf)?,
            metadata: Decodable::decode(buf)?,
            payer: Decodable::decode(buf)?,
        })
    }

    fn encode_signing_payload(&self, domain: u8, sender: &Option<Address>, out: &mut dyn BufMut) {
        out.put_slice(&[EIP8430_TX_TYPE_ID, domain]);
        Header { list: true, payload_length: self.fields_len(sender) }.encode(out);
        self.encode_fields(sender, out);
    }

    /// Sender digest, including the original wire sender.
    pub fn sender_signature_hash(&self) -> B256 {
        self.signature_hash()
    }

    /// Payer digest, bound to the resolved sender.
    pub fn payer_signature_hash(&self, sender: Address) -> B256 {
        let mut buf = Vec::new();
        self.encode_signing_payload(1, &Some(sender), &mut buf);
        keccak256(buf)
    }

    /// Fee-independent replay ID for a nonce-free transaction.
    pub fn replay_id(&self, sender: Address) -> Option<B256> {
        if self.nonce_key != U256::MAX {
            return None;
        }
        let payload_length = self.chain_id.length() +
            sender.length() +
            self.valid_after.length() +
            self.valid_before.length() +
            self.payload_len() +
            self.payer.length();
        let header = Header { list: true, payload_length };
        let mut buf = Vec::with_capacity(2 + header.length_with_payload());
        buf.put_slice(&[EIP8430_TX_TYPE_ID, 2]);
        header.encode(&mut buf);
        self.chain_id.encode(&mut buf);
        sender.encode(&mut buf);
        self.valid_after.encode(&mut buf);
        self.valid_before.encode(&mut buf);
        self.encode_payload(&mut buf);
        self.payer.encode(&mut buf);
        Some(keccak256(buf))
    }
}

impl Encodable for TxEip8430 {
    fn length(&self) -> usize {
        Header { list: true, payload_length: self.fields_len(&self.sender) }.length_with_payload()
    }

    fn encode(&self, out: &mut dyn BufMut) {
        Header { list: true, payload_length: self.fields_len(&self.sender) }.encode(out);
        self.encode_fields(&self.sender, out);
    }
}

impl Decodable for TxEip8430 {
    fn decode(buf: &mut &[u8]) -> alloy_rlp::Result<Self> {
        let mut fields = Header::decode_bytes(buf, true)?;
        let body = Self::decode_fields(&mut fields)?;
        if !fields.is_empty() {
            return Err(Error::UnexpectedLength);
        }
        Ok(body)
    }
}

impl Typed2718 for TxEip8430 {
    fn ty(&self) -> u8 {
        EIP8430_TX_TYPE_ID
    }
}

impl SignableTransaction<Signature> for TxEip8430 {
    fn set_chain_id(&mut self, chain_id: ChainId) {
        self.chain_id = chain_id;
    }

    fn encode_for_signing(&self, out: &mut dyn BufMut) {
        self.encode_signing_payload(0, &self.sender, out);
    }

    fn payload_len_for_signature(&self) -> usize {
        2 + self.length()
    }
}
impl Transaction for TxEip8430 {
    fn chain_id(&self) -> Option<ChainId> {
        Some(self.chain_id)
    }

    fn nonce(&self) -> u64 {
        self.nonce_sequence
    }

    fn gas_limit(&self) -> u64 {
        self.gas_limit
    }

    fn gas_price(&self) -> Option<u128> {
        None
    }

    fn max_fee_per_gas(&self) -> u128 {
        self.max_fee_per_gas
    }

    fn max_priority_fee_per_gas(&self) -> Option<u128> {
        Some(self.max_priority_fee_per_gas)
    }

    fn max_fee_per_blob_gas(&self) -> Option<u128> {
        None
    }

    fn priority_fee_or_price(&self) -> u128 {
        self.max_priority_fee_per_gas
    }

    fn effective_gas_price(&self, base_fee: Option<u64>) -> u128 {
        base_fee.map_or(self.max_fee_per_gas, |bf| {
            (bf as u128).saturating_add(self.max_priority_fee_per_gas).min(self.max_fee_per_gas)
        })
    }

    fn is_dynamic_fee(&self) -> bool {
        true
    }

    fn kind(&self) -> TxKind {
        TxKind::Call(Address::ZERO)
    }

    fn is_create(&self) -> bool {
        false
    }

    fn value(&self) -> U256 {
        U256::ZERO
    }

    fn input(&self) -> &Bytes {
        static EMPTY: Bytes = Bytes::new();
        &EMPTY
    }

    fn access_list(&self) -> Option<&AccessList> {
        None
    }

    fn blob_versioned_hashes(&self) -> Option<&[B256]> {
        None
    }

    fn authorization_list(&self) -> Option<&[SignedAuthorization]> {
        None
    }
}
