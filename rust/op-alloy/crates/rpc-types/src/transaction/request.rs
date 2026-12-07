use alloc::vec::Vec;
use alloy_consensus::{
    Sealed, SignableTransaction, Signed, TxEip1559, TxEip4844, TypedTransaction,
};
use alloy_eips::eip7702::SignedAuthorization;
use alloy_network_primitives::TransactionBuilder7702;
#[cfg(feature = "std")]
use alloy_primitives::ChainId;
use alloy_primitives::{Address, Bytes, Signature, TxKind, U256};
use alloy_rpc_types_eth::{AccessList, TransactionInput, TransactionRequest};
use op_alloy_consensus::{
    OpTxEnvelope, OpTypedTransaction, POST_EXEC_TX_TYPE_ID, TxDeposit, TxPostExec,
};
use serde::{Deserialize, Serialize};

/// Builder for [`OpTypedTransaction`].
#[derive(
    Clone,
    Debug,
    Default,
    PartialEq,
    Eq,
    Hash,
    derive_more::AsRef,
    derive_more::AsMut,
    Serialize,
    Deserialize,
)]
pub struct OpTransactionRequest {
    #[serde(flatten)]
    #[as_ref]
    #[as_mut]
    standard: TransactionRequest,
    #[serde(flatten)]
    aa: AaFields,
}

use op_alloy_consensus::{
    EIP8430_TX_TYPE_ID, TxEip8430,
    transaction::eip8430::{AccountChange, BoundedList, Call, Payer},
};

#[derive(Clone, Debug, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct AaFields {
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

impl From<TransactionRequest> for OpTransactionRequest {
    fn from(standard: TransactionRequest) -> Self {
        Self { standard, aa: AaFields::default() }
    }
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
            aa: AaFields {
                sender: body.sender,
                nonce_key: Some(body.nonce_key),
                valid_after: Some(body.valid_after),
                valid_before: Some(body.valid_before),
                account_changes: Some(body.account_changes),
                calls: Some(body.calls),
                metadata: Some(body.metadata),
                payer: Some(body.payer),
                ..Default::default()
            },
        }
    }
}

impl OpTransactionRequest {
    /// Wire authentication supplied by the caller, before simulation substitutes fee placeholders.
    pub fn aa_authentication(&self) -> (Option<&Bytes>, Option<&Bytes>) {
        (self.aa.sender_auth.as_ref(), self.aa.payer_auth.as_ref())
    }

    /// Whether the request selects an AA transaction or supplies AA-only fields.
    pub fn is_aa(&self) -> bool {
        self.standard.transaction_type == Some(EIP8430_TX_TYPE_ID) || self.aa != AaFields::default()
    }

    /// Returns missing or incompatible fields for building a signed AA body.
    pub fn aa_missing_keys(&self) -> Vec<&'static str> {
        let mut missing = Vec::new();
        for (ok, name) in [
            (self.standard.transaction_type.is_none_or(|t| t == EIP8430_TX_TYPE_ID), "type"),
            (self.standard.chain_id.is_some(), "chainId"),
            (self.standard.nonce.is_some(), "nonce"),
            (self.standard.gas.is_some(), "gas"),
            (self.standard.max_fee_per_gas.is_some(), "maxFeePerGas"),
            (self.standard.max_priority_fee_per_gas.is_some(), "maxPriorityFeePerGas"),
            (self.aa.nonce_key.is_some(), "nonceKey"),
            (self.aa.valid_after.is_some(), "validAfter"),
            (self.aa.valid_before.is_some(), "validBefore"),
            (self.aa.calls.is_some(), "calls"),
            (self.aa.account_changes.is_some(), "accountChanges"),
            (self.aa.metadata.is_some(), "metadata"),
        ] {
            if !ok {
                missing.push(name);
            }
        }
        missing
    }

    /// Sets the `from` field in the call to the provided address
    #[inline]
    pub const fn from(mut self, from: Address) -> Self {
        self.standard.from = Some(from);
        self
    }

    /// Sets the transactions type for the transactions.
    #[doc(alias = "tx_type")]
    pub const fn transaction_type(mut self, transaction_type: u8) -> Self {
        self.standard.transaction_type = Some(transaction_type);
        self
    }

    /// Sets the gas limit for the transaction.
    pub const fn gas_limit(mut self, gas_limit: u64) -> Self {
        self.standard.gas = Some(gas_limit);
        self
    }

    /// Sets the nonce for the transaction.
    pub const fn nonce(mut self, nonce: u64) -> Self {
        self.standard.nonce = Some(nonce);
        self
    }

    /// Sets the maximum fee per gas for the transaction.
    pub const fn max_fee_per_gas(mut self, max_fee_per_gas: u128) -> Self {
        self.standard.max_fee_per_gas = Some(max_fee_per_gas);
        self
    }

    /// Sets the maximum priority fee per gas for the transaction.
    pub const fn max_priority_fee_per_gas(mut self, max_priority_fee_per_gas: u128) -> Self {
        self.standard.max_priority_fee_per_gas = Some(max_priority_fee_per_gas);
        self
    }

    /// Sets the recipient address for the transaction.
    #[inline]
    pub const fn to(mut self, to: Address) -> Self {
        self.standard.to = Some(TxKind::Call(to));
        self
    }

    /// Sets the value (amount) for the transaction.
    pub const fn value(mut self, value: U256) -> Self {
        self.standard.value = Some(value);
        self
    }

    /// Sets the access list for the transaction.
    pub fn access_list(mut self, access_list: AccessList) -> Self {
        self.standard.access_list = Some(access_list);
        self
    }

    /// Sets the input data for the transaction.
    pub fn input(mut self, input: TransactionInput) -> Self {
        self.standard.input = input;
        self
    }

    /// Builds [`OpTypedTransaction`] from this builder. See [`TransactionRequest::build_typed_tx`]
    /// for more info.
    ///
    /// Note that EIP-4844 transactions are not supported by Optimism and will be converted into
    /// EIP-1559 transactions.
    pub fn build_typed_tx(self) -> Result<OpTypedTransaction, Self> {
        if self.is_aa() {
            if !self.aa_missing_keys().is_empty() {
                return Err(self);
            }
            let tx = TxEip8430 {
                chain_id: self.standard.chain_id.unwrap(),
                nonce_sequence: self.standard.nonce.unwrap(),
                gas_limit: self.standard.gas.unwrap(),
                max_fee_per_gas: self.standard.max_fee_per_gas.unwrap(),
                max_priority_fee_per_gas: self.standard.max_priority_fee_per_gas.unwrap(),
                sender: self.aa.sender,
                nonce_key: self.aa.nonce_key.unwrap(),
                valid_after: self.aa.valid_after.unwrap(),
                valid_before: self.aa.valid_before.unwrap(),
                account_changes: self.aa.account_changes.unwrap(),
                calls: self.aa.calls.unwrap(),
                metadata: self.aa.metadata.unwrap(),
                payer: self.aa.payer.unwrap_or_default(),
            };
            return Ok(tx.into());
        }
        let tx =
            self.standard.build_typed_tx().map_err(<Self as From<TransactionRequest>>::from)?;
        match tx {
            TypedTransaction::Legacy(tx) => Ok(OpTypedTransaction::Legacy(tx)),
            TypedTransaction::Eip1559(tx) => Ok(OpTypedTransaction::Eip1559(tx)),
            TypedTransaction::Eip2930(tx) => Ok(OpTypedTransaction::Eip2930(tx)),
            TypedTransaction::Eip4844(tx) => {
                let tx: TxEip4844 = tx.into();
                Ok(OpTypedTransaction::Eip1559(TxEip1559 {
                    chain_id: tx.chain_id,
                    nonce: tx.nonce,
                    gas_limit: tx.gas_limit,
                    max_priority_fee_per_gas: tx.max_priority_fee_per_gas,
                    max_fee_per_gas: tx.max_fee_per_gas,
                    to: TxKind::Call(tx.to),
                    value: tx.value,
                    access_list: tx.access_list,
                    input: tx.input,
                }))
            }
            TypedTransaction::Eip7702(tx) => Ok(OpTypedTransaction::Eip7702(tx)),
        }
    }
}

impl TryFrom<OpTransactionRequest> for TransactionRequest {
    type Error = OpTransactionRequest;
    fn try_from(value: OpTransactionRequest) -> Result<Self, Self::Error> {
        if value.is_aa() {
            return Err(value);
        }
        Ok(value.standard)
    }
}

impl From<TxDeposit> for OpTransactionRequest {
    fn from(tx: TxDeposit) -> Self {
        let TxDeposit {
            source_hash: _,
            from,
            to,
            mint: _,
            value,
            gas_limit,
            is_system_transaction: _,
            input,
            // Mantle BVM_ETH fields: OpTransactionRequest has no corresponding concept — ignore.
            eth_value: _,
            eth_tx_value: _,
        } = tx;

        TransactionRequest {
            from: Some(from),
            to: Some(to),
            value: Some(value),
            gas: Some(gas_limit),
            input: input.into(),
            ..Default::default()
        }
        .into()
    }
}

impl From<Sealed<TxDeposit>> for OpTransactionRequest {
    fn from(value: Sealed<TxDeposit>) -> Self {
        value.into_inner().into()
    }
}

impl From<TxPostExec> for OpTransactionRequest {
    fn from(tx: TxPostExec) -> Self {
        TransactionRequest {
            from: Some(tx.signer_address()),
            transaction_type: Some(POST_EXEC_TX_TYPE_ID),
            gas: Some(0),
            nonce: Some(0),
            value: Some(U256::ZERO),
            input: tx.input.into(),
            ..Default::default()
        }
        .into()
    }
}

impl<T> From<Signed<T, Signature>> for OpTransactionRequest
where
    T: SignableTransaction<Signature> + Into<TransactionRequest>,
{
    fn from(value: Signed<T, Signature>) -> Self {
        #[cfg(feature = "k256")]
        let from = value.recover_signer().ok();
        #[cfg(not(feature = "k256"))]
        let from = None;

        let mut inner: TransactionRequest = value.strip_signature().into();
        inner.from = from;

        inner.into()
    }
}

impl From<OpTypedTransaction> for OpTransactionRequest {
    fn from(tx: OpTypedTransaction) -> Self {
        match tx {
            OpTypedTransaction::Legacy(tx) => <TransactionRequest as From<_>>::from(tx).into(),
            OpTypedTransaction::Eip2930(tx) => <TransactionRequest as From<_>>::from(tx).into(),
            OpTypedTransaction::Eip1559(tx) => <TransactionRequest as From<_>>::from(tx).into(),
            OpTypedTransaction::Eip7702(tx) => <TransactionRequest as From<_>>::from(tx).into(),
            OpTypedTransaction::Eip8430(tx) => tx.into(),
            OpTypedTransaction::Deposit(tx) => tx.into(),
            OpTypedTransaction::PostExec(tx) => tx.into(),
        }
    }
}

impl From<OpTxEnvelope> for OpTransactionRequest {
    fn from(value: OpTxEnvelope) -> Self {
        match value {
            OpTxEnvelope::Eip2930(tx) => tx.into(),
            OpTxEnvelope::Eip1559(tx) => tx.into(),
            OpTxEnvelope::Eip7702(tx) => tx.into(),
            OpTxEnvelope::Deposit(tx) => tx.into(),
            OpTxEnvelope::PostExec(tx) => tx.into_inner().into(),
            OpTxEnvelope::Legacy(tx) => tx.into(),
            OpTxEnvelope::Eip8430(tx) => {
                let sender_auth = tx.sender_auth().clone();
                let payer_auth = tx.payer_auth().clone();
                #[cfg(feature = "k256")]
                let from =
                    alloy_consensus::transaction::SignerRecoverable::recover_signer(&tx).ok();
                let mut request: Self = tx.into_body().into();
                request.aa.sender_auth = Some(sender_auth);
                request.aa.payer_auth = Some(payer_auth);
                #[cfg(feature = "k256")]
                {
                    request.standard.from = from;
                }
                request
            }
        }
    }
}

impl From<super::Transaction> for OpTransactionRequest {
    fn from(tx: super::Transaction) -> Self {
        let recovered = tx.inner.into_recovered();
        let from = recovered.signer();
        let mut req: Self = recovered.into_inner().into();
        req.standard.from = Some(from);
        req
    }
}

impl TransactionBuilder7702 for OpTransactionRequest {
    fn authorization_list(&self) -> Option<&Vec<SignedAuthorization>> {
        self.as_ref().authorization_list()
    }

    fn set_authorization_list(&mut self, authorization_list: Vec<SignedAuthorization>) {
        self.as_mut().set_authorization_list(authorization_list);
    }
}

#[cfg(feature = "std")]
impl alloy_network::TransactionBuilder for OpTransactionRequest {
    fn chain_id(&self) -> Option<ChainId> {
        self.as_ref().chain_id()
    }

    fn set_chain_id(&mut self, chain_id: ChainId) {
        self.as_mut().set_chain_id(chain_id);
    }

    fn nonce(&self) -> Option<u64> {
        self.as_ref().nonce()
    }

    fn set_nonce(&mut self, nonce: u64) {
        self.as_mut().set_nonce(nonce);
    }

    fn take_nonce(&mut self) -> Option<u64> {
        self.as_mut().nonce.take()
    }

    fn input(&self) -> Option<&Bytes> {
        self.as_ref().input()
    }

    fn set_input<T: Into<Bytes>>(&mut self, input: T) {
        self.as_mut().set_input(input);
    }

    fn from(&self) -> Option<Address> {
        self.as_ref().from()
    }

    fn set_from(&mut self, from: Address) {
        self.as_mut().set_from(from);
    }

    fn kind(&self) -> Option<TxKind> {
        self.as_ref().kind()
    }

    fn clear_kind(&mut self) {
        self.as_mut().clear_kind();
    }

    fn set_kind(&mut self, kind: TxKind) {
        self.as_mut().set_kind(kind);
    }

    fn value(&self) -> Option<U256> {
        self.as_ref().value()
    }

    fn set_value(&mut self, value: U256) {
        self.as_mut().set_value(value);
    }

    fn gas_price(&self) -> Option<u128> {
        self.as_ref().gas_price()
    }

    fn set_gas_price(&mut self, gas_price: u128) {
        self.as_mut().set_gas_price(gas_price);
    }

    fn max_fee_per_gas(&self) -> Option<u128> {
        self.as_ref().max_fee_per_gas()
    }

    fn set_max_fee_per_gas(&mut self, max_fee_per_gas: u128) {
        self.as_mut().set_max_fee_per_gas(max_fee_per_gas);
    }

    fn max_priority_fee_per_gas(&self) -> Option<u128> {
        self.as_ref().max_priority_fee_per_gas()
    }

    fn set_max_priority_fee_per_gas(&mut self, max_priority_fee_per_gas: u128) {
        self.as_mut().set_max_priority_fee_per_gas(max_priority_fee_per_gas);
    }

    fn gas_limit(&self) -> Option<u64> {
        self.as_ref().gas_limit()
    }

    fn set_gas_limit(&mut self, gas_limit: u64) {
        self.as_mut().set_gas_limit(gas_limit);
    }

    fn access_list(&self) -> Option<&AccessList> {
        self.as_ref().access_list()
    }

    fn set_access_list(&mut self, access_list: AccessList) {
        self.as_mut().set_access_list(access_list);
    }
}
