//! Contains Deposit transaction parts.
use revm::primitives::{B256, U256};

/// Deposit transaction type.
pub const DEPOSIT_TRANSACTION_TYPE: u8 = 0x7E;

/// Deposit transaction parts.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize))]
pub struct DepositTransactionParts {
    /// Source hash of the deposit transaction.
    pub source_hash: B256,
    /// Minted value of the deposit transaction.
    pub mint: Option<U256>,
    /// Whether the transaction is a system transaction.
    pub is_system_transaction: bool,
    /// EthValue means L2 BVM_ETH mint tag, nil means that there is no need to mint BVM_ETH.
    ///
    /// `[MANTLE]` `U256`, matching op-node's `big.Int`; see the note on `OpTxTr::eth_value` in
    /// `transaction::abstraction`.
    pub eth_value: Option<U256>,
    /// EthTxValue means L2 BVM_ETH tx tag, nil means that there is no need to transfer BVM_ETH to
    /// msg.To.
    pub eth_tx_value: Option<U256>,
}

impl DepositTransactionParts {
    /// Create a new deposit transaction parts.
    pub const fn new(
        source_hash: B256,
        mint: Option<U256>,
        is_system_transaction: bool,
        eth_value: Option<U256>,
        eth_tx_value: Option<U256>,
    ) -> Self {
        Self { source_hash, mint, is_system_transaction, eth_value, eth_tx_value }
    }
}

#[cfg(all(test, feature = "serde"))]
mod tests {
    use super::*;
    use revm::primitives::b256;

    // [MANTLE] `eth_value` / `eth_tx_value` are `U256`, like `mint`, so all three serialize as a
    // quoted hex quantity (`"0x64"`). This struct is an internal EVM input — no wire format or
    // external consumer serializes it — so the shape is free to differ from
    // `op_alloy_consensus::TxDeposit`'s.
    #[test]
    fn serialize_deserialize_json_deposit_tx_parts() {
        let parts = DepositTransactionParts::new(
            b256!("0xe927a1448525fb5d32cb50ee1408461a945ba6c39bd5cf5621407d500ecc8de9"),
            Some(U256::from(0x34)),
            false,
            Some(U256::from(100u128)),
            Some(U256::from(100u128)),
        );
        let response = r#"{"source_hash":"0xe927a1448525fb5d32cb50ee1408461a945ba6c39bd5cf5621407d500ecc8de9","mint":"0x34","is_system_transaction":false,"eth_value":"0x64","eth_tx_value":"0x64"}"#;

        // serialize
        let json = serde_json::to_string(&parts).unwrap();
        assert_eq!(json.as_str(), response);

        // deserialize
        let deposit_tx_parts: DepositTransactionParts = serde_json::from_str(response).unwrap();
        assert_eq!(
            deposit_tx_parts,
            DepositTransactionParts::new(
                b256!("0xe927a1448525fb5d32cb50ee1408461a945ba6c39bd5cf5621407d500ecc8de9"),
                Some(U256::from(0x34)),
                false,
                Some(U256::from(100u128)),
                Some(U256::from(100u128)),
            )
        );
    }

    #[test]
    fn serialize_json_deposit_tx_parts_with_bvm_eth() {
        let response = r#"{"source_hash":"0xe927a1448525fb5d32cb50ee1408461a945ba6c39bd5cf5621407d500ecc8de9","mint":"0x34","is_system_transaction":false,"eth_value":"0x64","eth_tx_value":"0x64"}"#;

        let deposit_tx_parts: DepositTransactionParts = serde_json::from_str(response).unwrap();
        assert_eq!(
            deposit_tx_parts,
            DepositTransactionParts::new(
                b256!("0xe927a1448525fb5d32cb50ee1408461a945ba6c39bd5cf5621407d500ecc8de9"),
                Some(U256::from(0x34)),
                false,
                Some(U256::from(100u128)),
                Some(U256::from(100u128)),
            )
        );
    }
}
