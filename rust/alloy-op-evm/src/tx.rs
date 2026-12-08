//! [`OpTx`] newtype wrapper around [`OpTransaction<TxEnv>`].

use crate::block::OpTxEnv;
use alloy_consensus::{
    Signed, Transaction, TxEip1559, TxEip2930, TxEip4844, TxEip4844Variant, TxEip7702, TxLegacy,
};
use alloy_eips::{Encodable2718, Typed2718, eip7594::Encodable7594};
use alloy_evm::{FromRecoveredTx, FromTxWithEncoded, IntoTxEnv, TransactionEnvMut};
use alloy_primitives::{Address, B256, Bytes, TxKind, U256};
use core::ops::{Deref, DerefMut};
use op_alloy::consensus::{OpTxEnvelope, TxDeposit, TxPostExec};
use op_revm::{OpTransaction, transaction::deposit::DepositTransactionParts};
use revm::context::TxEnv;

/// Helper to convert a deposit transaction into a [`TxEnv`].
fn deposit_tx_env(tx: &TxDeposit, caller: Address) -> TxEnv {
    TxEnv {
        tx_type: tx.ty(),
        caller,
        gas_limit: tx.gas_limit,
        kind: tx.to,
        value: tx.value,
        data: tx.input.clone(),
        ..Default::default()
    }
}

/// Builds the [`TxEnv`] for a post-exec transaction.
///
/// `chain_id` must be set explicitly: `TxEnv::default()` assumes mainnet (`Some(1)`), which fails
/// revm's chain-id validation on any other chain. The remaining fields mirror the transaction so
/// the env stays honest for anything that inspects it — post-exec transactions themselves are
/// never transacted (the EVM short-circuits them with the consensus-defined no-op result), and
/// preserving the zero gas limit ensures accidental execution fails intrinsic gas validation.
pub fn post_exec_tx_env(tx: &TxPostExec, caller: Address) -> TxEnv {
    TxEnv {
        caller,
        chain_id: tx.chain_id(),
        data: tx.input().clone(),
        gas_limit: tx.gas_limit(),
        kind: tx.kind(),
        tx_type: tx.ty(),
        ..Default::default()
    }
}

/// Newtype wrapper around [`OpTransaction<TxEnv>`] that allows implementing foreign traits.
#[derive(Clone, Debug, Default)]
pub struct OpTx(pub OpTransaction<TxEnv>);

impl From<OpTx> for OpTransaction<TxEnv> {
    fn from(tx: OpTx) -> Self {
        tx.0
    }
}

impl Deref for OpTx {
    type Target = OpTransaction<TxEnv>;

    fn deref(&self) -> &Self::Target {
        &self.0
    }
}

impl DerefMut for OpTx {
    fn deref_mut(&mut self) -> &mut Self::Target {
        &mut self.0
    }
}

impl IntoTxEnv<Self> for OpTx {
    fn into_tx_env(self) -> Self {
        self
    }
}

impl OpTxEnv for OpTx {
    fn encoded_bytes(&self) -> Option<&Bytes> {
        self.0.enveloped_tx.as_ref()
    }
}

/// UPSTREAM-MIRROR(delegate): revm-context-interface@43.0.2 `revm_context_interface::Transaction`
///
/// Forwards the required getters and `effective_gas_price` to the inner `OpTransaction<TxEnv>`,
/// which overrides `tx_type` and `effective_gas_price` for deposits. The remaining defaulted
/// methods (`max_fee_per_gas`, `total_blob_gas`, `calc_max_data_fee` and the balance-spending
/// helpers) are inherited from the trait and derive from the forwarded getters. On each bump
/// check for a new defaulted method that `OpTransaction<T>` overrides and forward it too;
/// `kona/bin/client/src/fpvm_evm/tx.rs` duplicates this impl and needs the same edit.
impl revm::context::Transaction for OpTx {
    type AccessListItem<'a>
        = <OpTransaction<TxEnv> as revm::context::Transaction>::AccessListItem<'a>
    where
        Self: 'a;
    type Authorization<'a>
        = <OpTransaction<TxEnv> as revm::context::Transaction>::Authorization<'a>
    where
        Self: 'a;

    fn tx_type(&self) -> u8 {
        self.0.tx_type()
    }
    fn caller(&self) -> Address {
        self.0.caller()
    }
    fn gas_limit(&self) -> u64 {
        self.0.gas_limit()
    }
    fn value(&self) -> U256 {
        self.0.value()
    }
    fn input(&self) -> &Bytes {
        self.0.input()
    }
    fn nonce(&self) -> u64 {
        revm::context::Transaction::nonce(&self.0)
    }
    fn kind(&self) -> TxKind {
        self.0.kind()
    }
    fn chain_id(&self) -> Option<u64> {
        self.0.chain_id()
    }
    fn gas_price(&self) -> u128 {
        self.0.gas_price()
    }
    fn access_list(&self) -> Option<impl Iterator<Item = Self::AccessListItem<'_>>> {
        self.0.access_list()
    }
    fn blob_versioned_hashes(&self) -> &[B256] {
        self.0.blob_versioned_hashes()
    }
    fn max_fee_per_blob_gas(&self) -> u128 {
        self.0.max_fee_per_blob_gas()
    }
    fn authorization_list_len(&self) -> usize {
        self.0.authorization_list_len()
    }
    fn authorization_list(&self) -> impl Iterator<Item = Self::Authorization<'_>> {
        self.0.authorization_list()
    }
    fn max_priority_fee_per_gas(&self) -> Option<u128> {
        self.0.max_priority_fee_per_gas()
    }
    fn effective_gas_price(&self, base_fee: u128) -> u128 {
        self.0.effective_gas_price(base_fee)
    }
}

impl revm::handler::SystemCallTx for OpTx {
    fn new_system_tx_with_caller(
        caller: Address,
        system_contract_address: Address,
        data: Bytes,
    ) -> Self {
        Self(OpTransaction::new_system_tx_with_caller(caller, system_contract_address, data))
    }
}

impl op_revm::transaction::OpTxTr for OpTx {
    fn aa_input(&self) -> Option<&op_revm::transaction::AaTxInput> {
        self.0.aa.as_ref()
    }
    fn enveloped_tx(&self) -> Option<&Bytes> {
        self.0.enveloped_tx()
    }

    fn source_hash(&self) -> Option<B256> {
        self.0.source_hash()
    }

    fn mint(&self) -> Option<U256> {
        self.0.mint()
    }

    fn is_system_transaction(&self) -> bool {
        self.0.is_system_transaction()
    }

    fn eth_value(&self) -> Option<U256> {
        self.0.eth_value()
    }

    fn eth_tx_value(&self) -> Option<U256> {
        self.0.eth_tx_value()
    }
}

/// Errors from binding native AA material to an execution environment.
#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
pub enum AaInputError {
    /// A signed environment is missing its original envelope or signed material.
    #[error("missing signed AA material")]
    MissingSignedInput,
    /// The bytes to be charged for L1 data differ from the signed transaction.
    #[error("AA envelope bytes do not match the signed transaction")]
    RawMismatch,
    /// Sender or payer authentication failed.
    #[error(transparent)]
    Authorization(#[from] op_alloy::consensus::transaction::eip8430::AuthorizationError),
    /// Effective gas is unrepresentable.
    #[error(transparent)]
    Protocol(#[from] op_alloy::consensus::transaction::eip8430::ProtocolError),
    /// The recovered sender differs from the EVM caller.
    #[error("AA caller does not match the authenticated sender")]
    CallerMismatch,
    /// Simulation material reached a consensus execution context.
    #[error("AA simulation requires an RPC simulation context")]
    SimulationOnly,
    /// The execution fields differ from the signed body.
    #[error("AA execution fields differ from the signed transaction")]
    EnvironmentMismatch,
}

fn aa_base_env(body: &op_alloy::consensus::TxEip8430, caller: Address) -> TxEnv {
    TxEnv {
        tx_type: body.ty(),
        caller,
        chain_id: Some(body.chain_id),
        nonce: body.nonce_sequence,
        gas_limit: body.gas_limit.saturating_add(body.payer.auth_cost()),
        gas_price: body.max_fee_per_gas,
        gas_priority_fee: Some(body.max_priority_fee_per_gas),
        kind: TxKind::Call(Address::ZERO),
        value: U256::ZERO,
        data: Bytes::new(),
        ..Default::default()
    }
}

/// Builds the signed native AA environment and retains the caller-supplied wire bytes.
pub fn signed_aa_tx_env(
    tx: &op_alloy::consensus::SignedEip8430,
    caller: Address,
    encoded: Bytes,
) -> OpTransaction<TxEnv> {
    OpTransaction {
        base: aa_base_env(tx.body(), caller),
        aa: Some(op_revm::transaction::AaTxInput::Signed(alloc::sync::Arc::new(tx.clone()))),
        enveloped_tx: Some(encoded),
        deposit: Default::default(),
    }
}

impl OpTx {
    /// Checks material from either signed conversion before its identities or gas are consumed.
    pub fn validate_signed_aa(
        &self,
    ) -> Result<op_alloy::consensus::transaction::eip8430::AuthorizedEip8430<'_>, AaInputError>
    {
        use op_revm::transaction::AaTxInput;
        let (Some(AaTxInput::Signed(signed)), Some(raw)) = (&self.aa, &self.enveloped_tx) else {
            return Err(AaInputError::MissingSignedInput);
        };
        if signed.encoded_2718().as_slice() != raw.as_ref() {
            return Err(AaInputError::RawMismatch);
        }
        let authorized = signed.authorize()?;
        if self.base.caller != authorized.sender() {
            return Err(AaInputError::CallerMismatch);
        }
        signed.body().effective_gas_limit()?;
        if self.base != aa_base_env(signed.body(), authorized.sender()) ||
            self.deposit != Default::default()
        {
            return Err(AaInputError::EnvironmentMismatch);
        }
        Ok(authorized)
    }
}

/// Constructs a simulation input from the normalized request body and optional authentication.
/// The deterministic fee encoding is used only for L1 data fees.
pub fn simulation_aa_tx_env(
    body: op_alloy::consensus::TxEip8430,
    from: Option<Address>,
    sender_auth: Option<&Bytes>,
    payer_auth: Option<&Bytes>,
) -> Result<OpTx, AaInputError> {
    use op_alloy::consensus::{
        SignedEip8430,
        transaction::eip8430::{AuthorizationError, Payer},
    };
    use op_revm::transaction::{AaTxInput, SimulationPayer};
    fn fee_auth(auth: Option<&Bytes>, named: bool) -> Result<Bytes, AuthorizationError> {
        let prefix = Address::with_last_byte(1);
        if let Some(auth) = auth.filter(|bytes| !bytes.is_empty()) {
            if auth.len() != if named { 85 } else { 65 } ||
                (named && !auth.starts_with(prefix.as_slice()))
            {
                return Err(AuthorizationError::Format);
            }
            return Ok(auth.clone());
        }
        let mut bytes = alloc::vec::Vec::new();
        if named {
            bytes.extend_from_slice(prefix.as_slice());
        }
        bytes.extend_from_slice(&[0xff; 65]);
        Ok(bytes.into())
    }
    body.effective_gas_limit()?;
    if body.sender.zip(from).is_some_and(|(sender, from)| sender != from) {
        return Err(AaInputError::CallerMismatch);
    }
    let requested_sender = body.sender.or(from);
    let sender = requested_sender.unwrap_or_default();
    let sender_fee_auth = fee_auth(sender_auth, body.sender.is_some())?;
    let (payer, payer_fee_auth) = match body.payer {
        Payer::SelfPay => {
            if payer_auth.is_some_and(|bytes| !bytes.is_empty()) {
                return Err(AuthorizationError::Format.into());
            }
            (SimulationPayer::Known(sender), Bytes::new())
        }
        Payer::Named(named) => {
            (SimulationPayer::Known(named.address()), fee_auth(payer_auth, true)?)
        }
        Payer::Open => {
            let encoded = fee_auth(payer_auth, false)?;
            let recovered = requested_sender.zip(payer_auth).and_then(|(sender, auth)| {
                SignedEip8430::recover_open_payer(&body, sender, auth).ok()
            });
            (recovered.map_or(SimulationPayer::Unspecified, SimulationPayer::Known), encoded)
        }
    };
    let base = aa_base_env(&body, sender);
    let fee_tx = SignedEip8430::new(body, sender_fee_auth, payer_fee_auth);
    let fee_bytes = fee_tx.encoded_2718().into();
    Ok(OpTx(OpTransaction {
        base,
        enveloped_tx: Some(fee_bytes),
        deposit: Default::default(),
        aa: Some(AaTxInput::Simulation {
            body: alloc::sync::Arc::new(fee_tx.into_body()),
            sender,
            payer,
        }),
    }))
}

impl OpTx {
    /// Resolves the two execution identities using the mode of the consuming EVM.
    pub fn validate_aa_input(
        &self,
        mode: op_revm::AaExecutionMode,
    ) -> Result<(Address, op_revm::transaction::SimulationPayer), AaInputError> {
        use op_revm::transaction::{AaTxInput, SimulationPayer};
        match &self.aa {
            Some(AaTxInput::Simulation { body, sender, payer }) => {
                if mode != op_revm::AaExecutionMode::RpcSimulation {
                    return Err(AaInputError::SimulationOnly);
                }
                body.effective_gas_limit()?;
                if self.enveloped_tx.is_none() || self.base != aa_base_env(body, *sender) {
                    return Err(AaInputError::EnvironmentMismatch);
                }
                Ok((*sender, *payer))
            }
            _ => {
                let auth = self.validate_signed_aa()?;
                Ok((auth.sender(), SimulationPayer::Known(auth.payer())))
            }
        }
    }
}

impl FromRecoveredTx<OpTxEnvelope> for OpTx {
    fn from_recovered_tx(tx: &OpTxEnvelope, sender: Address) -> Self {
        let encoded = tx.encoded_2718();
        Self::from_encoded_tx(tx, sender, encoded.into())
    }
}

impl FromTxWithEncoded<OpTxEnvelope> for OpTx {
    fn from_encoded_tx(tx: &OpTxEnvelope, caller: Address, encoded: Bytes) -> Self {
        match tx {
            OpTxEnvelope::Eip8430(tx) => Self(signed_aa_tx_env(tx, caller, encoded)),
            OpTxEnvelope::Legacy(tx) => Self::from_encoded_tx(tx, caller, encoded),
            OpTxEnvelope::Eip1559(tx) => Self::from_encoded_tx(tx, caller, encoded),
            OpTxEnvelope::Eip2930(tx) => Self::from_encoded_tx(tx, caller, encoded),
            OpTxEnvelope::Eip7702(tx) => Self::from_encoded_tx(tx, caller, encoded),
            OpTxEnvelope::Deposit(tx) => Self::from_encoded_tx(tx.inner(), caller, encoded),
            OpTxEnvelope::PostExec(tx) => Self::from_encoded_tx(tx.inner(), caller, encoded),
        }
    }
}

/// Generates [`FromRecoveredTx`] and [`FromTxWithEncoded`] impls for [`OpTx`] from a
/// `Signed<$tx>` and bare `$tx` type. The bare type conversion creates the [`TxEnv`] via
/// [`FromRecoveredTx`] and wraps it in an [`OpTransaction`].
macro_rules! impl_from_tx {
    ($($tx:ty),+ $(,)?) => {
        $(
            impl FromRecoveredTx<Signed<$tx>> for OpTx {
                fn from_recovered_tx(tx: &Signed<$tx>, sender: Address) -> Self {
                    let encoded = tx.encoded_2718();
                    Self::from_encoded_tx(tx, sender, encoded.into())
                }
            }

            impl FromTxWithEncoded<Signed<$tx>> for OpTx {
                fn from_encoded_tx(tx: &Signed<$tx>, caller: Address, encoded: Bytes) -> Self {
                    Self::from_encoded_tx(tx.tx(), caller, encoded)
                }
            }

            impl FromTxWithEncoded<$tx> for OpTx {
                fn from_encoded_tx(tx: &$tx, caller: Address, encoded: Bytes) -> Self {
                    let base = TxEnv::from_recovered_tx(tx, caller);
                    Self(OpTransaction {
                        base,
                        aa:None,
                        enveloped_tx: Some(encoded),
                        deposit: Default::default(),
                    })
                }
            }
        )+
    };
}

impl_from_tx!(TxLegacy, TxEip2930, TxEip1559, TxEip4844, TxEip7702);

/// `TxEip4844Variant<T>` conversion is not necessary for `OpTx`, but it's useful
/// sugar for Foundry.
impl<T> FromRecoveredTx<Signed<TxEip4844Variant<T>>> for OpTx
where
    T: Encodable7594 + Send + Sync,
{
    fn from_recovered_tx(tx: &Signed<TxEip4844Variant<T>>, sender: Address) -> Self {
        let encoded = tx.encoded_2718();
        Self::from_encoded_tx(tx, sender, encoded.into())
    }
}

impl<T> FromTxWithEncoded<Signed<TxEip4844Variant<T>>> for OpTx {
    fn from_encoded_tx(tx: &Signed<TxEip4844Variant<T>>, caller: Address, encoded: Bytes) -> Self {
        Self::from_encoded_tx(tx.tx(), caller, encoded)
    }
}

impl<T> FromTxWithEncoded<TxEip4844Variant<T>> for OpTx {
    fn from_encoded_tx(tx: &TxEip4844Variant<T>, caller: Address, encoded: Bytes) -> Self {
        let base = TxEnv::from_recovered_tx(tx, caller);
        Self(OpTransaction {
            base,
            aa: None,
            enveloped_tx: Some(encoded),
            deposit: Default::default(),
        })
    }
}

impl FromRecoveredTx<TxDeposit> for OpTx {
    fn from_recovered_tx(tx: &TxDeposit, sender: Address) -> Self {
        let encoded = tx.encoded_2718();
        Self::from_encoded_tx(tx, sender, encoded.into())
    }
}

impl FromTxWithEncoded<TxDeposit> for OpTx {
    fn from_encoded_tx(tx: &TxDeposit, caller: Address, encoded: Bytes) -> Self {
        let base = deposit_tx_env(tx, caller);
        let deposit = DepositTransactionParts {
            source_hash: tx.source_hash,
            mint: Some(tx.mint),
            is_system_transaction: tx.is_system_transaction,
            // Mantle BVM_ETH: `TxDeposit.eth_value` (`U256`) -> `DepositTransactionParts
            // .eth_value` (`Option<U256>`). Treat 0 as "no mint" -> None; otherwise Some(...).
            eth_value: (!tx.eth_value.is_zero()).then_some(tx.eth_value),
            eth_tx_value: tx.eth_tx_value,
        };
        Self(OpTransaction { base, aa: None, enveloped_tx: Some(encoded), deposit })
    }
}

impl FromRecoveredTx<TxPostExec> for OpTx {
    fn from_recovered_tx(tx: &TxPostExec, _sender: Address) -> Self {
        let encoded = tx.encoded_2718();
        Self::from_encoded_tx(tx, Address::ZERO, encoded.into())
    }
}

impl FromTxWithEncoded<TxPostExec> for OpTx {
    fn from_encoded_tx(tx: &TxPostExec, caller: Address, encoded: Bytes) -> Self {
        let base = post_exec_tx_env(tx, caller);
        Self(OpTransaction {
            base,
            aa: None,
            enveloped_tx: Some(encoded),
            deposit: Default::default(),
        })
    }
}

impl TransactionEnvMut for OpTx {
    fn set_gas_limit(&mut self, gas_limit: u64) {
        self.0.base.gas_limit = gas_limit;
    }

    fn set_nonce(&mut self, nonce: u64) {
        self.0.base.nonce = nonce;
    }

    fn set_access_list(&mut self, access_list: alloy_eips::eip2930::AccessList) {
        self.0.base.set_access_list(access_list);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use alloc::vec;
    use alloy_consensus::TxType;
    use alloy_eips::eip2930::{AccessList, AccessListItem};
    use op_alloy::consensus::{
        DEPOSIT_TX_TYPE_ID, POST_EXEC_TX_TYPE_ID,
        post_exec::{SDMGasEntry, build_post_exec_tx},
    };

    #[test]
    fn signed_aa_execution_conversions() {
        use op_alloy::consensus::decode_2718_canonical;
        let cases: serde_json::Value =
            serde_json::from_str(include_str!("../../op-alloy/testdata/eip8430/v1.json")).unwrap();
        for group in ["transactions", "relatedTransactions", "boundaryTransactions"] {
            for row in cases[group].as_array().unwrap() {
                let get = |key: &str| row[key].clone();
                let raw: Bytes = serde_json::from_value(get("raw")).unwrap();
                let env: OpTxEnvelope = decode_2718_canonical(&raw).unwrap();
                let sender: Address = serde_json::from_value(get("resolvedSender")).unwrap();
                let payer: Address = serde_json::from_value(get("resolvedPayer")).unwrap();
                for mut tx in [
                    OpTx::from_recovered_tx(&env, sender),
                    OpTx::from_encoded_tx(&env, sender, raw.clone()),
                ] {
                    assert_eq!(tx.validate_signed_aa().unwrap().payer(), payer);
                    assert_eq!(
                        tx.base.gas_limit,
                        row["gas"]["effectiveGasLimit"].as_u64().unwrap()
                    );
                    tx.base.gas_limit -= 1;
                    assert_eq!(
                        tx.validate_signed_aa().unwrap_err(),
                        AaInputError::EnvironmentMismatch
                    );
                }
                assert_eq!(
                    OpTx::from_recovered_tx(&env, Address::ZERO).validate_signed_aa().unwrap_err(),
                    AaInputError::CallerMismatch
                );
                assert_eq!(
                    OpTx::from_encoded_tx(&env, sender, Bytes::new())
                        .validate_signed_aa()
                        .unwrap_err(),
                    AaInputError::RawMismatch
                );
            }
        }
    }

    #[test]
    fn simulation_identity_and_fee_encoding() {
        use op_alloy::consensus::{
            SignedEip8430, decode_2718_canonical, transaction::eip8430::Payer,
        };
        use op_revm::{
            AaExecutionMode::{Consensus, RpcSimulation},
            transaction::SimulationPayer,
        };
        let vectors: serde_json::Value =
            serde_json::from_str(include_str!("../../op-alloy/testdata/eip8430/v1.json")).unwrap();
        for row in vectors["transactions"].as_array().unwrap() {
            let raw: Bytes = serde_json::from_value(row["raw"].clone()).unwrap();
            let body = decode_2718_canonical::<SignedEip8430>(&raw).unwrap().into_body();
            let sender = serde_json::from_value(row["resolvedSender"].clone()).unwrap();
            let payer = serde_json::from_value(row["resolvedPayer"].clone()).unwrap();
            let unsigned = simulation_aa_tx_env(body.clone(), Some(sender), None, None).unwrap();
            assert_eq!(unsigned.validate_aa_input(Consensus), Err(AaInputError::SimulationOnly));
            let (_, sim_payer) = unsigned.validate_aa_input(RpcSimulation).unwrap();
            assert_eq!(
                sim_payer,
                if body.payer == Payer::Open {
                    SimulationPayer::Unspecified
                } else {
                    SimulationPayer::Known(payer)
                }
            );
            let fee_tx: SignedEip8430 =
                decode_2718_canonical(unsigned.enveloped_tx.as_ref().unwrap()).unwrap();
            assert_eq!(fee_tx.body(), &body);
            assert_eq!(fee_tx.sender_auth().len(), if body.sender.is_some() { 85 } else { 65 });
            assert_eq!(
                fee_tx.payer_auth().len(),
                match body.payer {
                    Payer::SelfPay => 0,
                    Payer::Named(_) => 85,
                    Payer::Open => 65,
                }
            );
            let payer_auth: Bytes = serde_json::from_value(row["payerAuth"].clone()).unwrap();
            if body.payer == Payer::Open && body.sender.is_none() {
                let omitted =
                    simulation_aa_tx_env(body.clone(), None, None, Some(&payer_auth)).unwrap();
                assert_eq!(
                    omitted.validate_aa_input(RpcSimulation).unwrap(),
                    (Address::ZERO, SimulationPayer::Unspecified)
                );
                let encoded: SignedEip8430 =
                    decode_2718_canonical(omitted.enveloped_tx.as_ref().unwrap()).unwrap();
                assert_eq!(encoded.payer_auth(), &payer_auth);
                let explicit = simulation_aa_tx_env(
                    body.clone(),
                    Some(Address::ZERO),
                    None,
                    Some(&payer_auth),
                )
                .unwrap();
                let recovered =
                    SignedEip8430::recover_open_payer(&body, Address::ZERO, &payer_auth).unwrap();
                assert_eq!(
                    explicit.validate_aa_input(RpcSimulation).unwrap(),
                    (Address::ZERO, SimulationPayer::Known(recovered))
                );
            }
            let signed_payer =
                simulation_aa_tx_env(body.clone(), Some(sender), None, Some(&payer_auth)).unwrap();
            assert_eq!(
                signed_payer.validate_aa_input(RpcSimulation).unwrap(),
                (sender, SimulationPayer::Known(payer))
            );
            if body.sender.is_some() {
                assert!(matches!(
                    simulation_aa_tx_env(body, Some(Address::ZERO), None, None),
                    Err(AaInputError::CallerMismatch)
                ));
            }
        }
    }

    #[test_case::test_case(TxType::Legacy as u8, TxType::Eip2930 as u8; "legacy")]
    #[test_case::test_case(TxType::Eip2930 as u8, TxType::Eip2930 as u8; "eip2930")]
    #[test_case::test_case(TxType::Eip1559 as u8, TxType::Eip1559 as u8; "eip1559")]
    #[test_case::test_case(DEPOSIT_TX_TYPE_ID, DEPOSIT_TX_TYPE_ID; "deposit")]
    #[test_case::test_case(POST_EXEC_TX_TYPE_ID, POST_EXEC_TX_TYPE_ID; "post_exec")]
    fn set_access_list_updates_transaction_type(tx_type: u8, expected_type: u8) {
        let mut tx = OpTx::default();
        tx.0.base.tx_type = tx_type;
        let access_list = AccessList(vec![AccessListItem {
            address: Address::from([0x11; 20]),
            storage_keys: vec![B256::ZERO],
        }]);

        tx.set_access_list(access_list.clone());

        assert_eq!(tx.0.base.access_list, access_list);
        assert_eq!(tx.0.base.tx_type, expected_type);
    }

    #[test]
    fn post_exec_tx_env_reflects_transaction_fields() {
        let tx = build_post_exec_tx(42, vec![SDMGasEntry { index: 0, gas_refund: 7 }]);

        let env = OpTx::from_recovered_tx(&tx, Address::from([0x11; 20]));

        assert_eq!(env.base.tx_type, POST_EXEC_TX_TYPE_ID);
        assert_eq!(env.base.caller, Address::ZERO);
        assert_eq!(env.base.chain_id, None);
        assert_eq!(env.base.gas_limit, 0);
        assert_eq!(env.base.data, tx.input);
        assert_eq!(env.base.kind, TxKind::Call(Address::ZERO));
        assert_eq!(env.enveloped_tx, Some(Bytes::from(tx.encoded_2718())));
    }

    #[test]
    fn post_exec_tx_env_mirrors_transaction() {
        let tx = build_post_exec_tx(7, vec![SDMGasEntry { index: 0, gas_refund: 42 }]);
        let env = OpTx::from_encoded_tx(&tx, Address::ZERO, tx.encoded_2718().into());

        let expected = TxEnv {
            tx_type: tx.ty(),
            caller: Address::ZERO,
            kind: tx.kind(),
            gas_limit: tx.gas_limit(),
            chain_id: tx.chain_id(),
            data: tx.input().clone(),
            ..Default::default()
        };
        assert_eq!(env.0.base, expected);
    }
}
