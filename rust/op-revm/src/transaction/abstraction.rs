//! Optimism transaction abstraction containing the `[OpTxTr]` trait and corresponding
//! `[OpTransaction]` type.
use super::deposit::{DEPOSIT_TRANSACTION_TYPE, DepositTransactionParts};
use auto_impl::auto_impl;
use revm::{
    context::{
        TxEnv,
        tx::{TxEnvBuildError, TxEnvBuilder},
    },
    context_interface::transaction::Transaction,
    handler::SystemCallTx,
    primitives::{Address, B256, Bytes, TxKind, U256},
};
use std::vec;

/// Optimism Transaction trait.
#[auto_impl(&, &mut, Box, Arc)]
pub trait OpTxTr: Transaction {
    // [MANTLE] Expose native material through the transaction trait.
    /// Native AA execution input, if present.
    fn eip8430_input(&self) -> Option<&Eip8430TxParts> {
        None
    }

    /// [MANTLE] Owned handle to the same material returned by `eip8430_input`.
    /// Native environments clone their Arc to avoid copying the phase lists.
    fn shared_eip8430_input(&self) -> Option<std::sync::Arc<Eip8430TxParts>> {
        self.eip8430_input().cloned().map(std::sync::Arc::new)
    }

    /// [MANTLE] Confirms all raw deposit fields are absent for an AA input.
    fn has_empty_eip8430_deposit_fields(&self) -> bool {
        false
    }

    /// Enveloped transaction bytes.
    fn enveloped_tx(&self) -> Option<&Bytes>;

    /// Source hash of the deposit transaction.
    fn source_hash(&self) -> Option<B256>;

    /// Mint of the deposit transaction
    fn mint(&self) -> Option<U256>;

    /// Whether the transaction is a system transaction
    fn is_system_transaction(&self) -> bool;

    /// Returns `true` if transaction is of type [`DEPOSIT_TRANSACTION_TYPE`].
    fn is_deposit(&self) -> bool {
        self.tx_type() == DEPOSIT_TRANSACTION_TYPE
    }

    /// `[MANTLE]` `BVM_ETH` values are `U256`, not `u128`.
    ///
    /// `_ethValue` / `_ethTxValue` reach the chain through `OptimismPortal.depositTransaction`,
    /// which takes them as unbounded `uint256`, and op-node decodes the full 32-byte word into a
    /// `big.Int` (op-node/rollup/derive/deposit_log.go). Narrowing to `u128` silently produced a
    /// different value — and therefore a different deposit hash and post-state — from op-node for
    /// anything at or above 2^128, which any EOA could trigger with one L1 transaction.
    ///
    /// Widening is wire-compatible: RLP encodes integers as minimal big-endian, so `u128` and
    /// `U256` are byte-identical below 2^128. The `BVM_ETH` arithmetic in `bvm_eth.rs` was
    /// already
    /// `U256` throughout — only this boundary was narrow.
    fn eth_value(&self) -> Option<U256>;

    /// Returns the eth tx value of the deposit transaction
    fn eth_tx_value(&self) -> Option<U256>;
}

// [MANTLE] Keep signed and RPC-only inputs distinct.
/// Native AA inputs carried across execution-environment conversion.
#[derive(Clone, Debug, PartialEq, Eq)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize))]
pub enum Eip8430TxParts {
    /// Immutable signed transaction. The original bytes are in the enclosing transaction.
    Signed(op_alloy_consensus::SignedEip8430),
    /// RPC-only material with the sender and payer resolved for this request.
    Simulation {
        /// Unsigned request body.
        body: op_alloy_consensus::TxEip8430,
        /// Sender selected by the request converter.
        sender: Address,
        /// Payment identity, preserving whether it was determined by the request.
        payer: Eip8430SimulationPayer,
    },
}

/// Known or still-open payer in an unsigned simulation.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize))]
pub enum Eip8430SimulationPayer {
    /// Payer provided by the request or recovered from payer authentication.
    Known(Address),
    /// Open payer without a co-signature.
    Unspecified,
}

impl Eip8430SimulationPayer {
    /// Identity exposed to simulated calls. Unspecified payers skip the fee-balance check.
    pub fn address(self) -> Address {
        match self {
            Self::Known(address) => address,
            Self::Unspecified => {
                revm::primitives::address!("0000000000000000000000000000000000008130")
            }
        }
    }
}

/// Optimism transaction.
#[derive(Clone, Debug, PartialEq, Eq)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize))]
pub struct OpTransaction<T: Transaction> {
    /// Base transaction fields.
    pub base: T,
    // [MANTLE] Share the optional native input and preserve the existing serialized key.
    /// Native AA material; ordinary transactions omit this field.
    #[cfg_attr(
        feature = "serde",
        serde(default, rename = "aa", skip_serializing_if = "Option::is_none")
    )]
    pub eip8430: Option<std::sync::Arc<Eip8430TxParts>>,
    /// An enveloped EIP-2718 typed transaction
    ///
    /// This is used to compute the L1 tx cost using the L1 block info, as
    /// opposed to requiring downstream apps to compute the cost
    /// externally.
    pub enveloped_tx: Option<Bytes>,
    /// Deposit transaction parts.
    pub deposit: DepositTransactionParts,
}

impl<T: Transaction> AsRef<T> for OpTransaction<T> {
    fn as_ref(&self) -> &T {
        &self.base
    }
}

impl<T: Transaction> OpTransaction<T> {
    /// Create a new Optimism transaction.
    pub fn new(base: T) -> Self {
        Self {
            base,
            eip8430: None,
            enveloped_tx: None,
            deposit: DepositTransactionParts::default(),
        }
    }
}

impl OpTransaction<TxEnv> {
    /// Create a new Optimism transaction.
    pub fn builder() -> OpTransactionBuilder {
        OpTransactionBuilder::new()
    }
}

impl Default for OpTransaction<TxEnv> {
    fn default() -> Self {
        Self {
            base: TxEnv::default(),
            eip8430: None,
            enveloped_tx: Some(vec![0x00].into()),
            deposit: DepositTransactionParts::default(),
        }
    }
}

impl<TX: Transaction + SystemCallTx> SystemCallTx for OpTransaction<TX> {
    fn new_system_tx_with_caller(
        caller: Address,
        system_contract_address: Address,
        data: Bytes,
    ) -> Self {
        let mut tx =
            Self::new(TX::new_system_tx_with_caller(caller, system_contract_address, data));

        tx.enveloped_tx = Some(Bytes::default());

        tx
    }
}

/// UPSTREAM-MIRROR(delegate): revm-context-interface@43.0.2 `revm_context_interface::Transaction`
///
/// Forwards the primitive getters to `self.base` and overrides `tx_type` and
/// `effective_gas_price` for deposits. Everything not listed here inherits the upstream
/// default — currently `total_blob_gas`, `calc_max_data_fee`, `max_balance_spending`,
/// `ensure_enough_balance`, `effective_balance_spending` and `gas_balance_spending`, all of
/// which are built from the getters above and so stay consistent. On each bump check for
/// newly defaulted methods. If the inner `T` overrides one, this wrapper must forward it;
/// inheriting the generic default can silently diverge from `self.base`.
impl<T: Transaction> Transaction for OpTransaction<T> {
    type AccessListItem<'a>
        = T::AccessListItem<'a>
    where
        T: 'a;
    type Authorization<'a>
        = T::Authorization<'a>
    where
        T: 'a;

    fn tx_type(&self) -> u8 {
        // If this is a deposit transaction (has source_hash set), return deposit type
        if self.deposit.source_hash == B256::ZERO {
            self.base.tx_type()
        } else {
            DEPOSIT_TRANSACTION_TYPE
        }
    }

    fn caller(&self) -> Address {
        self.base.caller()
    }

    fn gas_limit(&self) -> u64 {
        self.base.gas_limit()
    }

    fn value(&self) -> U256 {
        self.base.value()
    }

    fn input(&self) -> &Bytes {
        self.base.input()
    }

    fn nonce(&self) -> u64 {
        self.base.nonce()
    }

    fn kind(&self) -> TxKind {
        self.base.kind()
    }

    fn chain_id(&self) -> Option<u64> {
        self.base.chain_id()
    }

    fn access_list(&self) -> Option<impl Iterator<Item = Self::AccessListItem<'_>>> {
        self.base.access_list()
    }

    fn max_priority_fee_per_gas(&self) -> Option<u128> {
        self.base.max_priority_fee_per_gas()
    }

    fn max_fee_per_gas(&self) -> u128 {
        self.base.max_fee_per_gas()
    }

    fn gas_price(&self) -> u128 {
        self.base.gas_price()
    }

    fn blob_versioned_hashes(&self) -> &[B256] {
        self.base.blob_versioned_hashes()
    }

    fn max_fee_per_blob_gas(&self) -> u128 {
        self.base.max_fee_per_blob_gas()
    }

    fn effective_gas_price(&self, base_fee: u128) -> u128 {
        // Deposit transactions use gas_price directly
        if self.tx_type() == DEPOSIT_TRANSACTION_TYPE {
            return self.gas_price();
        }
        self.base.effective_gas_price(base_fee)
    }

    fn authorization_list_len(&self) -> usize {
        self.base.authorization_list_len()
    }

    fn authorization_list(&self) -> impl Iterator<Item = Self::Authorization<'_>> {
        self.base.authorization_list()
    }
}

impl<T: Transaction> OpTxTr for OpTransaction<T> {
    fn eip8430_input(&self) -> Option<&Eip8430TxParts> {
        self.eip8430.as_deref()
    }
    fn shared_eip8430_input(&self) -> Option<std::sync::Arc<Eip8430TxParts>> {
        self.eip8430.clone()
    }
    fn has_empty_eip8430_deposit_fields(&self) -> bool {
        self.deposit == DepositTransactionParts::default()
    }
    fn enveloped_tx(&self) -> Option<&Bytes> {
        self.enveloped_tx.as_ref()
    }

    fn source_hash(&self) -> Option<B256> {
        if self.tx_type() != DEPOSIT_TRANSACTION_TYPE {
            return None;
        }
        Some(self.deposit.source_hash)
    }

    fn mint(&self) -> Option<U256> {
        self.deposit.mint
    }

    fn is_system_transaction(&self) -> bool {
        self.deposit.is_system_transaction
    }

    fn eth_value(&self) -> Option<U256> {
        self.deposit.eth_value.filter(|v| !v.is_zero())
    }

    fn eth_tx_value(&self) -> Option<U256> {
        self.deposit.eth_tx_value.filter(|v| !v.is_zero())
    }
}

/// Builder for constructing [`OpTransaction`] instances
#[derive(Default, Debug)]
pub struct OpTransactionBuilder {
    base: TxEnvBuilder,
    enveloped_tx: Option<Bytes>,
    deposit: DepositTransactionParts,
}

impl OpTransactionBuilder {
    /// Create a new builder with default values
    pub fn new() -> Self {
        Self {
            base: TxEnvBuilder::new(),
            enveloped_tx: None,
            deposit: DepositTransactionParts::default(),
        }
    }

    /// Set the base transaction builder based for `TxEnvBuilder`.
    pub fn base(mut self, base: TxEnvBuilder) -> Self {
        self.base = base;
        self
    }

    /// Set the enveloped transaction bytes.
    pub fn enveloped_tx(mut self, enveloped_tx: Option<Bytes>) -> Self {
        self.enveloped_tx = enveloped_tx;
        self
    }

    /// Set the source hash of the deposit transaction.
    pub const fn source_hash(mut self, source_hash: B256) -> Self {
        self.deposit.source_hash = source_hash;
        self
    }

    /// Set the mint of the deposit transaction.
    pub const fn mint(mut self, mint: U256) -> Self {
        self.deposit.mint = Some(mint);
        self
    }

    /// Set the deposit transaction to be a system transaction.
    pub const fn is_system_transaction(mut self) -> Self {
        self.deposit.is_system_transaction = true;
        self
    }

    /// Set the deposit transaction to not be a system transaction.
    pub const fn not_system_transaction(mut self) -> Self {
        self.deposit.is_system_transaction = false;
        self
    }

    /// Set the deposit transaction to be a deposit transaction.
    pub fn is_deposit_tx(mut self) -> Self {
        self.base = self.base.tx_type(Some(DEPOSIT_TRANSACTION_TYPE));
        self
    }

    /// Build the [`OpTransaction`] with default values for missing fields.
    ///
    /// This is useful for testing and debugging where it is not necessary to
    /// have full [`OpTransaction`] instance.
    ///
    /// If the transaction is a deposit (either `tx_type == DEPOSIT_TRANSACTION_TYPE` or
    /// `source_hash != B256::ZERO`), set the transaction type accordingly and ensure the
    /// `enveloped_tx` is removed (`None`). For non-deposit transactions, ensure
    /// `enveloped_tx` is set.
    pub fn build_fill(mut self) -> OpTransaction<TxEnv> {
        let tx_type = self.base.get_tx_type();
        if tx_type.is_some() {
            if tx_type == Some(DEPOSIT_TRANSACTION_TYPE) {
                // source hash is required for deposit transactions
                if self.deposit.source_hash == B256::ZERO {
                    self.deposit.source_hash = B256::from([1u8; 32]);
                }
                // deposit transactions should not carry enveloped bytes
                self.enveloped_tx = None;
            } else {
                // enveloped is required for non-deposit transactions
                self.enveloped_tx = Some(vec![0x00].into());
            }
        } else if self.deposit.source_hash != B256::ZERO {
            // if type is not set and source hash is set, set the transaction type to deposit
            self.base = self.base.tx_type(Some(DEPOSIT_TRANSACTION_TYPE));
            // deposit transactions should not carry enveloped bytes
            self.enveloped_tx = None;
        } else if self.enveloped_tx.is_none() {
            // if type is not set and source hash is not set, set the enveloped transaction to
            // something.
            self.enveloped_tx = Some(vec![0x00].into());
        }

        let base = self.base.build_fill();

        OpTransaction {
            base,
            eip8430: None,
            enveloped_tx: self.enveloped_tx,
            deposit: self.deposit,
        }
    }

    /// Build the [`OpTransaction`] instance, return error if the transaction is not valid.
    pub fn build(mut self) -> Result<OpTransaction<TxEnv>, OpBuildError> {
        let tx_type = self.base.get_tx_type();
        if tx_type.is_some() {
            if Some(DEPOSIT_TRANSACTION_TYPE) == tx_type {
                // if tx type is deposit, check if source hash is set
                if self.deposit.source_hash == B256::ZERO {
                    return Err(OpBuildError::MissingSourceHashForDeposit);
                }
            } else if self.enveloped_tx.is_none() {
                // enveloped is required for non-deposit transactions
                return Err(OpBuildError::MissingEnvelopedTxBytes);
            }
        } else if self.deposit.source_hash != B256::ZERO {
            // if type is not set and source hash is set, set the transaction type to deposit
            self.base = self.base.tx_type(Some(DEPOSIT_TRANSACTION_TYPE));
        } else if self.enveloped_tx.is_none() {
            // tx is not deposit and enveloped is required
            return Err(OpBuildError::MissingEnvelopedTxBytes);
        }

        let base = self.base.build()?;

        Ok(OpTransaction {
            base,
            eip8430: None,
            enveloped_tx: self.enveloped_tx,
            deposit: self.deposit,
        })
    }
}

/// Error type for building [`TxEnv`]
#[derive(Clone, Copy, Debug, Hash, PartialEq, Eq, PartialOrd, Ord)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize))]
pub enum OpBuildError {
    /// Base transaction build error
    Base(TxEnvBuildError),
    /// Missing enveloped transaction bytes
    MissingEnvelopedTxBytes,
    /// Missing source hash for deposit transaction
    MissingSourceHashForDeposit,
}

impl From<TxEnvBuildError> for OpBuildError {
    fn from(error: TxEnvBuildError) -> Self {
        Self::Base(error)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use revm::{
        context_interface::Transaction,
        primitives::{Address, B256},
    };

    #[cfg(feature = "serde")]
    #[test]
    fn eip8430_parts_preserve_the_serialized_aa_field() {
        let mut tx = OpTransaction::<TxEnv>::default();
        let ordinary = serde_json::to_value(&tx).unwrap();
        assert!(ordinary.get("aa").is_none());
        assert_eq!(tx, serde_json::from_value(ordinary).unwrap());

        tx.eip8430 = Some(std::sync::Arc::new(Eip8430TxParts::Simulation {
            body: op_alloy_consensus::TxEip8430::default(),
            sender: Address::ZERO,
            payer: Eip8430SimulationPayer::Unspecified,
        }));
        let encoded = serde_json::to_value(&tx).unwrap();
        assert!(encoded["aa"]["Simulation"].is_object());
        assert!(encoded.get("eip8430").is_none());
        assert_eq!(tx, serde_json::from_value(encoded).unwrap());
    }

    #[test]
    fn test_deposit_transaction_fields() {
        let op_tx = OpTransaction {
            eip8430: None,
            base: TxEnv {
                tx_type: DEPOSIT_TRANSACTION_TYPE,
                gas_limit: 10,
                gas_price: 100,
                gas_priority_fee: Some(5),
                ..Default::default()
            },
            enveloped_tx: None,
            deposit: DepositTransactionParts {
                is_system_transaction: false,
                mint: Some(U256::ZERO),
                source_hash: B256::default(),
                eth_value: Some(U256::from(100u128)),
                eth_tx_value: Some(U256::from(100u128)),
            },
        };
        // Verify transaction type
        assert_eq!(op_tx.tx_type(), DEPOSIT_TRANSACTION_TYPE);
        // Verify common fields access
        assert_eq!(op_tx.gas_limit(), 10);
        assert_eq!(op_tx.kind(), revm::primitives::TxKind::Call(Address::ZERO));
        // Verify gas related calculations - deposit transactions use gas_price for effective gas
        // price
        assert_eq!(op_tx.effective_gas_price(90), 100);
        assert_eq!(op_tx.max_fee_per_gas(), 100);
    }

    #[test]
    fn test_eth_value_filtering() {
        let op_tx = OpTransaction {
            eip8430: None,
            base: TxEnv::default(),
            enveloped_tx: None,
            deposit: DepositTransactionParts {
                source_hash: B256::ZERO,
                mint: None,
                is_system_transaction: false,
                eth_tx_value: Some(U256::from(0u128)),
                eth_value: Some(U256::from(0u128)),
            },
        };
        assert_eq!(op_tx.eth_value(), None);
        assert_eq!(op_tx.eth_tx_value(), None);
    }
}
