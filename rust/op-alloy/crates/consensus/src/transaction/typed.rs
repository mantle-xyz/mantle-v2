pub use crate::transaction::envelope::OpTypedTransaction;
use crate::{
    OpTxEnvelope, OpTxType, TxDeposit, TxEip8430, TxPostExec,
    transaction::eip8430::SingleSignatureError,
};
use alloy_consensus::{
    EthereumTypedTransaction, SignableTransaction, TxEip1559, TxEip2930, TxEip7702, TxLegacy,
    TypedTransaction, error::ValueError,
};

use alloy_primitives::{B256, ChainId, Signature, bytes::BufMut};

impl From<TxLegacy> for OpTypedTransaction {
    fn from(tx: TxLegacy) -> Self {
        Self::Legacy(tx)
    }
}

impl From<TxEip2930> for OpTypedTransaction {
    fn from(tx: TxEip2930) -> Self {
        Self::Eip2930(tx)
    }
}

impl From<TxEip1559> for OpTypedTransaction {
    fn from(tx: TxEip1559) -> Self {
        Self::Eip1559(tx)
    }
}

impl From<TxEip7702> for OpTypedTransaction {
    fn from(tx: TxEip7702) -> Self {
        Self::Eip7702(tx)
    }
}

impl From<TxDeposit> for OpTypedTransaction {
    fn from(tx: TxDeposit) -> Self {
        Self::Deposit(tx)
    }
}

// [MANTLE] Represent the native body in typed transactions.
impl From<TxEip8430> for OpTypedTransaction {
    fn from(tx: TxEip8430) -> Self {
        Self::Eip8430(tx)
    }
}

impl From<TxPostExec> for OpTypedTransaction {
    fn from(tx: TxPostExec) -> Self {
        Self::PostExec(tx)
    }
}

impl From<OpTxEnvelope> for OpTypedTransaction {
    fn from(envelope: OpTxEnvelope) -> Self {
        match envelope {
            OpTxEnvelope::Legacy(tx) => Self::Legacy(tx.strip_signature()),
            OpTxEnvelope::Eip2930(tx) => Self::Eip2930(tx.strip_signature()),
            OpTxEnvelope::Eip1559(tx) => Self::Eip1559(tx.strip_signature()),
            OpTxEnvelope::Eip7702(tx) => Self::Eip7702(tx.strip_signature()),
            OpTxEnvelope::Deposit(tx) => Self::Deposit(tx.into_inner()),
            OpTxEnvelope::PostExec(tx) => Self::PostExec(tx.into_inner()),
            OpTxEnvelope::Eip8430(tx) => Self::Eip8430(tx.into_body()),
        }
    }
}

impl<Eip4844> TryFrom<OpTypedTransaction> for EthereumTypedTransaction<Eip4844> {
    type Error = ValueError<OpTypedTransaction>;

    fn try_from(value: OpTypedTransaction) -> Result<Self, Self::Error> {
        value.try_into_eth_variant()
    }
}

#[cfg(feature = "alloy-compat")]
// [MANTLE] Reject native transactions when an Ethereum-only request is required.
impl TryFrom<OpTypedTransaction> for alloy_rpc_types_eth::TransactionRequest {
    type Error = ValueError<OpTypedTransaction>;
    fn try_from(tx: OpTypedTransaction) -> Result<Self, Self::Error> {
        Ok(match tx {
            tx @ OpTypedTransaction::Eip8430(_) => {
                return Err(ValueError::new(tx, "native AA requires an OP transaction request"));
            }
            OpTypedTransaction::Legacy(tx) => tx.into(),
            OpTypedTransaction::Eip2930(tx) => tx.into(),
            OpTypedTransaction::Eip1559(tx) => tx.into(),
            OpTypedTransaction::Eip7702(tx) => tx.into(),
            OpTypedTransaction::Deposit(tx) => tx.into(),
            OpTypedTransaction::PostExec(tx) => tx.into(),
        })
    }
}

impl OpTypedTransaction {
    /// Return the [`OpTxType`] of the inner txn.
    pub const fn tx_type(&self) -> OpTxType {
        match self {
            Self::Legacy(_) => OpTxType::Legacy,
            Self::Eip2930(_) => OpTxType::Eip2930,
            Self::Eip1559(_) => OpTxType::Eip1559,
            Self::Eip7702(_) => OpTxType::Eip7702,
            Self::Deposit(_) => OpTxType::Deposit,
            Self::PostExec(_) => OpTxType::PostExec,
            Self::Eip8430(_) => OpTxType::Eip8430,
        }
    }

    /// Calculates the signing hash for the transaction.
    ///
    /// Returns `None` for unsigned transaction variants: [`TxDeposit`] and [`TxPostExec`].
    pub fn checked_signature_hash(&self) -> Option<B256> {
        match self {
            Self::Legacy(tx) => Some(tx.signature_hash()),
            Self::Eip2930(tx) => Some(tx.signature_hash()),
            Self::Eip1559(tx) => Some(tx.signature_hash()),
            Self::Eip7702(tx) => Some(tx.signature_hash()),
            Self::Eip8430(tx) => Some(tx.sender_signature_hash()),
            // Deposit and PostExec are system transactions with no signature hash.
            Self::Deposit(_) | Self::PostExec(_) => None,
        }
    }

    /// Return the inner legacy transaction if it exists.
    pub const fn legacy(&self) -> Option<&TxLegacy> {
        match self {
            Self::Legacy(tx) => Some(tx),
            _ => None,
        }
    }

    /// Return the inner EIP-2930 transaction if it exists.
    pub const fn eip2930(&self) -> Option<&TxEip2930> {
        match self {
            Self::Eip2930(tx) => Some(tx),
            _ => None,
        }
    }

    /// Return the inner EIP-1559 transaction if it exists.
    pub const fn eip1559(&self) -> Option<&TxEip1559> {
        match self {
            Self::Eip1559(tx) => Some(tx),
            _ => None,
        }
    }

    /// Return the inner deposit transaction if it exists.
    pub const fn deposit(&self) -> Option<&TxDeposit> {
        match self {
            Self::Deposit(tx) => Some(tx),
            _ => None,
        }
    }

    /// Return the inner post-exec transaction if it exists.
    pub const fn post_exec(&self) -> Option<&TxPostExec> {
        match self {
            Self::PostExec(tx) => Some(tx),
            _ => None,
        }
    }

    /// Returns `true` if transaction is deposit transaction.
    pub const fn is_deposit(&self) -> bool {
        matches!(self, Self::Deposit(_))
    }

    // [MANTLE] Check which native transactions a single signature can represent.
    /// Builds an envelope for variants accepting a single signature.
    pub fn into_envelope(self, signature: Signature) -> Result<OpTxEnvelope, SingleSignatureError> {
        OpTxEnvelope::new_unhashed(self, signature)
    }

    /// Attempts to convert the optimism variant into an ethereum [`TypedTransaction`].
    ///
    /// Returns the typed transaction as an error if it is a variant unsupported on ethereum:
    /// [`TxDeposit`] or [`TxPostExec`].
    pub fn try_into_eth(self) -> Result<TypedTransaction, ValueError<Self>> {
        self.try_into_eth_variant()
    }

    /// Attempts to convert the optimism variant into an ethereum [`TypedTransaction`].
    ///
    /// Returns the typed transaction as an error if it is a variant unsupported on ethereum:
    /// [`TxDeposit`] or [`TxPostExec`].
    pub fn try_into_eth_variant<Eip4844>(
        self,
    ) -> Result<EthereumTypedTransaction<Eip4844>, ValueError<Self>> {
        match self {
            Self::Legacy(tx) => Ok(tx.into()),
            Self::Eip2930(tx) => Ok(tx.into()),
            Self::Eip1559(tx) => Ok(tx.into()),
            Self::Eip7702(tx) => Ok(tx.into()),
            tx @ Self::Eip8430(_) => {
                Err(ValueError::new(tx, "native AA has no Ethereum typed transaction"))
            }
            tx @ Self::Deposit(_) => Err(ValueError::new(
                tx,
                "Deposit transactions cannot be converted to ethereum transaction",
            )),
            tx @ Self::PostExec(_) => Err(ValueError::new(
                tx,
                "PostExec transactions cannot be converted to ethereum transaction",
            )),
        }
    }
}

impl SignableTransaction<Signature> for OpTypedTransaction {
    fn set_chain_id(&mut self, chain_id: ChainId) {
        match self {
            Self::Eip8430(tx) => tx.set_chain_id(chain_id),
            Self::Legacy(tx) => tx.set_chain_id(chain_id),
            Self::Eip2930(tx) => tx.set_chain_id(chain_id),
            Self::Eip1559(tx) => tx.set_chain_id(chain_id),
            Self::Eip7702(tx) => tx.set_chain_id(chain_id),
            Self::Deposit(_) | Self::PostExec(_) => {}
        }
    }

    fn encode_for_signing(&self, out: &mut dyn BufMut) {
        match self {
            Self::Eip8430(tx) => tx.encode_for_signing(out),
            Self::Legacy(tx) => tx.encode_for_signing(out),
            Self::Eip2930(tx) => tx.encode_for_signing(out),
            Self::Eip1559(tx) => tx.encode_for_signing(out),
            Self::Eip7702(tx) => tx.encode_for_signing(out),
            Self::Deposit(_) | Self::PostExec(_) => {}
        }
    }

    fn payload_len_for_signature(&self) -> usize {
        match self {
            Self::Eip8430(tx) => tx.payload_len_for_signature(),
            Self::Legacy(tx) => tx.payload_len_for_signature(),
            Self::Eip2930(tx) => tx.payload_len_for_signature(),
            Self::Eip1559(tx) => tx.payload_len_for_signature(),
            Self::Eip7702(tx) => tx.payload_len_for_signature(),
            Self::Deposit(_) | Self::PostExec(_) => 0,
        }
    }
}
