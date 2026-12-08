//! EIP-8430 request normalization and authentication fields.
use super::OpTransactionRequest;
use alloc::{boxed::Box, vec::Vec};
use alloy_primitives::{Address, Bytes, U256};
use alloy_rpc_types_eth::TransactionRequest;
use op_alloy_consensus::{OpTypedTransaction, SignedEip8430};
use serde::{Deserialize, Deserializer, Serialize};

use op_alloy_consensus::{
    EIP8430_TX_TYPE_ID, TxEip8430,
    transaction::eip8430::{AccountChange, BoundedList, Call, Payer},
};

#[derive(Clone, Debug, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub(super) struct Eip8430Fields {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    sender: Option<Address>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    nonce_key: Option<U256>,
    #[serde(default, with = "alloy_serde::quantity::opt", skip_serializing_if = "Option::is_none")]
    valid_after: Option<u64>,
    #[serde(default, with = "alloy_serde::quantity::opt", skip_serializing_if = "Option::is_none")]
    valid_before: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    account_changes: Option<BoundedList<AccountChange, 1>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    calls: Option<BoundedList<Vec<Call>, 1024>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    metadata: Option<Bytes>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    payer: Option<Payer>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    sender_auth: Option<Bytes>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    payer_auth: Option<Bytes>,
}

pub(super) fn deserialize_fields<'de, D: Deserializer<'de>>(
    deserializer: D,
) -> Result<Option<Box<Eip8430Fields>>, D::Error> {
    let fields = Eip8430Fields::deserialize(deserializer)?;
    Ok((fields != Eip8430Fields::default()).then(|| Box::new(fields)))
}

impl From<TxEip8430> for OpTransactionRequest {
    fn from(body: TxEip8430) -> Self {
        Self {
            standard: TransactionRequest {
                transaction_type: Some(EIP8430_TX_TYPE_ID),
                chain_id: Some(body.chain_id),
                nonce: Some(body.nonce_sequence),
                gas: Some(body.gas_limit),
                max_fee_per_gas: Some(body.max_fee_per_gas),
                max_priority_fee_per_gas: Some(body.max_priority_fee_per_gas),
                ..Default::default()
            },
            eip8430: Some(Box::new(Eip8430Fields {
                sender: body.sender,
                nonce_key: Some(body.nonce_key),
                valid_after: Some(body.valid_after),
                valid_before: Some(body.valid_before),
                account_changes: Some(body.account_changes),
                calls: Some(body.calls),
                metadata: Some(body.metadata),
                payer: Some(body.payer),
                ..Default::default()
            })),
        }
    }
}

impl OpTransactionRequest {
    /// Wire authentication supplied by the caller, before simulation substitutes fee placeholders.
    pub fn eip8430_authentication(&self) -> (Option<&Bytes>, Option<&Bytes>) {
        self.eip8430.as_deref().map_or((None, None), |fields| {
            (fields.sender_auth.as_ref(), fields.payer_auth.as_ref())
        })
    }

    /// Whether the request selects an AA transaction or supplies AA-only fields.
    pub fn is_eip8430(&self) -> bool {
        self.standard.transaction_type == Some(EIP8430_TX_TYPE_ID) || self.eip8430.is_some()
    }

    /// Returns missing or incompatible fields for building a signed AA body.
    pub fn eip8430_missing_keys(&self) -> Vec<&'static str> {
        let empty = Eip8430Fields::default();
        let fields = self.eip8430.as_deref().unwrap_or(&empty);
        let mut missing = Vec::new();
        for (ok, name) in [
            (self.standard.transaction_type.is_none_or(|t| t == EIP8430_TX_TYPE_ID), "type"),
            (self.standard.chain_id.is_some(), "chainId"),
            (self.standard.nonce.is_some(), "nonce"),
            (self.standard.gas.is_some(), "gas"),
            (self.standard.max_fee_per_gas.is_some(), "maxFeePerGas"),
            (self.standard.max_priority_fee_per_gas.is_some(), "maxPriorityFeePerGas"),
            (fields.nonce_key.is_some(), "nonceKey"),
            (fields.valid_after.is_some(), "validAfter"),
            (fields.valid_before.is_some(), "validBefore"),
            (fields.calls.is_some(), "calls"),
            // The signed body has no top-level call. Accept the empty RPC projection.
            (self.standard.to.is_none(), "to"),
            (self.standard.value.is_none_or(|v| v.is_zero()), "value"),
            (self.standard.input.input.as_ref().is_none_or(|bytes| bytes.is_empty()), "input"),
            (self.standard.input.data.as_ref().is_none_or(|bytes| bytes.is_empty()), "data"),
            (fields.account_changes.is_some(), "accountChanges"),
            (fields.metadata.is_some(), "metadata"),
        ] {
            if !ok {
                missing.push(name);
            }
        }
        missing
    }

    pub(super) fn build_eip8430(self) -> Result<OpTypedTransaction, Self> {
        if !self.eip8430_missing_keys().is_empty() {
            return Err(self);
        }
        let fields = self.eip8430.expect("required EIP-8430 fields were checked");
        let tx = TxEip8430 {
            chain_id: self.standard.chain_id.unwrap(),
            nonce_sequence: self.standard.nonce.unwrap(),
            gas_limit: self.standard.gas.unwrap(),
            max_fee_per_gas: self.standard.max_fee_per_gas.unwrap(),
            max_priority_fee_per_gas: self.standard.max_priority_fee_per_gas.unwrap(),
            sender: fields.sender,
            nonce_key: fields.nonce_key.unwrap(),
            valid_after: fields.valid_after.unwrap(),
            valid_before: fields.valid_before.unwrap(),
            account_changes: fields.account_changes.unwrap(),
            calls: fields.calls.unwrap(),
            metadata: fields.metadata.unwrap(),
            payer: fields.payer.unwrap_or_default(),
        };
        Ok(tx.into())
    }
}

impl From<SignedEip8430> for OpTransactionRequest {
    fn from(tx: SignedEip8430) -> Self {
        let sender_auth = tx.sender_auth().clone();
        let payer_auth = tx.payer_auth().clone();
        #[cfg(feature = "k256")]
        let from = alloy_consensus::transaction::SignerRecoverable::recover_signer(&tx).ok();
        let mut request: Self = tx.into_body().into();
        let fields = request.eip8430.as_mut().expect("EIP-8430 body provides fields");
        fields.sender_auth = Some(sender_auth);
        fields.payer_auth = Some(payer_auth);
        #[cfg(feature = "k256")]
        {
            request.standard.from = from;
        }
        request
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::{Value, json};

    #[test]
    fn explicit_calls_reject_conflicting_top_level_fields() {
        let body = TxEip8430::default();
        let request: OpTransactionRequest = body.clone().into();
        let mut json = serde_json::to_value(request).unwrap();
        json["to"] = Value::Null;
        json["value"] = json!("0x0");
        json["input"] = json!("0x");
        let request = serde_json::from_value::<OpTransactionRequest>(json.clone()).unwrap();
        assert_eq!(request.build_typed_tx().unwrap(), OpTypedTransaction::Eip8430(body));

        for (key, value) in [
            ("to", json!(Address::ZERO)),
            ("value", json!("0x1")),
            ("input", json!("0x01")),
            ("data", json!("0x01")),
        ] {
            let mut conflict = json.clone();
            conflict[key] = value;
            let request: OpTransactionRequest = serde_json::from_value(conflict).unwrap();
            assert_eq!(request.eip8430_missing_keys(), [key]);
            assert!(request.build_typed_tx().is_err());
        }
    }

    #[test]
    fn flat_requests_allocate_only_for_eip8430_fields() {
        for value in [json!({}), json!({"type": "0x2", "nonce": "0x5"})] {
            let standard: TransactionRequest = serde_json::from_value(value.clone()).unwrap();
            let request: OpTransactionRequest = serde_json::from_value(value).unwrap();
            assert!(request.eip8430.is_none());
            assert!(!request.is_eip8430());
            assert_eq!(
                serde_json::to_value(request).unwrap(),
                serde_json::to_value(standard).unwrap()
            );
        }
        let typed: OpTransactionRequest = serde_json::from_value(json!({"type": "0x79"})).unwrap();
        assert!(typed.is_eip8430());
        assert!(typed.eip8430.is_none());
        assert!(typed.build_typed_tx().is_err());

        for payer in
            [Value::Null, json!("0x00"), json!("0x0000000000000000000000000000000000000042")]
        {
            let request: OpTransactionRequest =
                serde_json::from_value(json!({"nonceKey":"0x0", "payer":payer})).unwrap();
            assert!(request.is_eip8430());
            let roundtrip = serde_json::to_value(&request).unwrap();
            assert_eq!(roundtrip["nonceKey"], "0x0");
            assert_eq!(roundtrip["payer"], payer);
            assert!(roundtrip.get("eip8430").is_none());
            assert_eq!(request, serde_json::from_value(roundtrip).unwrap());
        }
        assert!(
            serde_json::from_value::<OpTransactionRequest>(json!({"nonceKey":"invalid"})).is_err()
        );
    }
}
