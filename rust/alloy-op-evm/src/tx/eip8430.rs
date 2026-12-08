//! EIP-8430 execution inputs and their binding to the transaction environment.
use super::OpTx;
use alloc::sync::Arc;
use alloy_eips::{Encodable2718, Typed2718};
use alloy_primitives::{Address, Bytes, TxKind, U256};
use op_revm::{OpTransaction, transaction::Eip8430TxParts};
use revm::context::TxEnv;

/// Errors from binding native AA material to an execution environment.
#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
pub enum Eip8430InputError {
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

fn eip8430_base_env(body: &op_alloy::consensus::TxEip8430, caller: Address) -> TxEnv {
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
pub fn signed_eip8430_tx_env(
    tx: &op_alloy::consensus::SignedEip8430,
    caller: Address,
    encoded: Bytes,
) -> OpTransaction<TxEnv> {
    OpTransaction {
        base: eip8430_base_env(tx.body(), caller),
        eip8430: Some(Arc::new(Eip8430TxParts::Signed(tx.clone()))),
        enveloped_tx: Some(encoded),
        deposit: Default::default(),
    }
}

impl OpTx {
    /// Checks material from either signed conversion before its identities or gas are consumed.
    pub fn validate_signed_eip8430(
        &self,
    ) -> Result<op_alloy::consensus::transaction::eip8430::AuthorizedEip8430<'_>, Eip8430InputError>
    {
        let (Some(Eip8430TxParts::Signed(signed)), Some(raw)) =
            (self.eip8430.as_deref(), &self.enveloped_tx)
        else {
            return Err(Eip8430InputError::MissingSignedInput);
        };
        if signed.encoded_2718().as_slice() != raw.as_ref() {
            return Err(Eip8430InputError::RawMismatch);
        }
        let authorized = signed.authorize()?;
        if self.base.caller != authorized.sender() {
            return Err(Eip8430InputError::CallerMismatch);
        }
        signed.body().effective_gas_limit()?;
        if self.base != eip8430_base_env(signed.body(), authorized.sender()) ||
            self.deposit != Default::default()
        {
            return Err(Eip8430InputError::EnvironmentMismatch);
        }
        Ok(authorized)
    }
}

/// Constructs a simulation input from the normalized request body and optional authentication.
/// The deterministic fee encoding is used only for L1 data fees.
pub fn simulation_eip8430_tx_env(
    body: op_alloy::consensus::TxEip8430,
    from: Option<Address>,
    sender_auth: Option<&Bytes>,
    payer_auth: Option<&Bytes>,
) -> Result<OpTx, Eip8430InputError> {
    use op_alloy::consensus::{
        SignedEip8430,
        transaction::eip8430::{AuthorizationError, Payer},
    };
    use op_revm::transaction::Eip8430SimulationPayer;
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
        return Err(Eip8430InputError::CallerMismatch);
    }
    let requested_sender = body.sender.or(from);
    let sender = requested_sender.unwrap_or_default();
    let sender_fee_auth = fee_auth(sender_auth, body.sender.is_some())?;
    let (payer, payer_fee_auth) = match body.payer {
        Payer::SelfPay => {
            if payer_auth.is_some_and(|bytes| !bytes.is_empty()) {
                return Err(AuthorizationError::Format.into());
            }
            (Eip8430SimulationPayer::Known(sender), Bytes::new())
        }
        Payer::Named(named) => {
            (Eip8430SimulationPayer::Known(named.address()), fee_auth(payer_auth, true)?)
        }
        Payer::Open => {
            let encoded = fee_auth(payer_auth, false)?;
            let recovered = requested_sender.zip(payer_auth).and_then(|(sender, auth)| {
                SignedEip8430::recover_open_payer(&body, sender, auth).ok()
            });
            (
                recovered
                    .map_or(Eip8430SimulationPayer::Unspecified, Eip8430SimulationPayer::Known),
                encoded,
            )
        }
    };
    let base = eip8430_base_env(&body, sender);
    let fee_tx = SignedEip8430::new(body, sender_fee_auth, payer_fee_auth);
    let fee_bytes = fee_tx.encoded_2718().into();
    Ok(OpTx(OpTransaction {
        base,
        enveloped_tx: Some(fee_bytes),
        deposit: Default::default(),
        eip8430: Some(Arc::new(Eip8430TxParts::Simulation {
            body: fee_tx.into_body(),
            sender,
            payer,
        })),
    }))
}

impl OpTx {
    /// Resolves the two execution identities using the mode of the consuming EVM.
    pub fn validate_eip8430_input(
        &self,
        mode: op_revm::Eip8430ExecutionMode,
    ) -> Result<(Address, op_revm::transaction::Eip8430SimulationPayer), Eip8430InputError> {
        use op_revm::transaction::Eip8430SimulationPayer;
        match self.eip8430.as_deref() {
            Some(Eip8430TxParts::Simulation { body, sender, payer }) => {
                if mode != op_revm::Eip8430ExecutionMode::RpcSimulation {
                    return Err(Eip8430InputError::SimulationOnly);
                }
                body.effective_gas_limit()?;
                if self.enveloped_tx.is_none() || self.base != eip8430_base_env(body, *sender) {
                    return Err(Eip8430InputError::EnvironmentMismatch);
                }
                Ok((*sender, *payer))
            }
            _ => {
                let auth = self.validate_signed_eip8430()?;
                Ok((auth.sender(), Eip8430SimulationPayer::Known(auth.payer())))
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use alloy_evm::{FromRecoveredTx, FromTxWithEncoded};
    use op_alloy::consensus::OpTxEnvelope;

    #[test]
    fn signed_eip8430_execution_conversions() {
        use op_alloy::consensus::decode_2718_canonical;
        let cases: serde_json::Value =
            serde_json::from_str(include_str!("../../../op-alloy/testdata/eip8430/v1.json"))
                .unwrap();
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
                    assert_eq!(tx.validate_signed_eip8430().unwrap().payer(), payer);
                    assert_eq!(
                        tx.base.gas_limit,
                        row["gas"]["effectiveGasLimit"].as_u64().unwrap()
                    );
                    tx.base.gas_limit -= 1;
                    assert_eq!(
                        tx.validate_signed_eip8430().unwrap_err(),
                        Eip8430InputError::EnvironmentMismatch
                    );
                }
                assert_eq!(
                    OpTx::from_recovered_tx(&env, Address::ZERO)
                        .validate_signed_eip8430()
                        .unwrap_err(),
                    Eip8430InputError::CallerMismatch
                );
                assert_eq!(
                    OpTx::from_encoded_tx(&env, sender, Bytes::new())
                        .validate_signed_eip8430()
                        .unwrap_err(),
                    Eip8430InputError::RawMismatch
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
            Eip8430ExecutionMode::{Consensus, RpcSimulation},
            transaction::Eip8430SimulationPayer,
        };
        let vectors: serde_json::Value =
            serde_json::from_str(include_str!("../../../op-alloy/testdata/eip8430/v1.json"))
                .unwrap();
        for row in vectors["transactions"].as_array().unwrap() {
            let raw: Bytes = serde_json::from_value(row["raw"].clone()).unwrap();
            let body = decode_2718_canonical::<SignedEip8430>(&raw).unwrap().into_body();
            let sender = serde_json::from_value(row["resolvedSender"].clone()).unwrap();
            let payer = serde_json::from_value(row["resolvedPayer"].clone()).unwrap();
            let unsigned =
                simulation_eip8430_tx_env(body.clone(), Some(sender), None, None).unwrap();
            assert_eq!(
                unsigned.validate_eip8430_input(Consensus),
                Err(Eip8430InputError::SimulationOnly)
            );
            let (_, sim_payer) = unsigned.validate_eip8430_input(RpcSimulation).unwrap();
            assert_eq!(
                sim_payer,
                if body.payer == Payer::Open {
                    Eip8430SimulationPayer::Unspecified
                } else {
                    Eip8430SimulationPayer::Known(payer)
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
                    simulation_eip8430_tx_env(body.clone(), None, None, Some(&payer_auth)).unwrap();
                assert_eq!(
                    omitted.validate_eip8430_input(RpcSimulation).unwrap(),
                    (Address::ZERO, Eip8430SimulationPayer::Unspecified)
                );
                let encoded: SignedEip8430 =
                    decode_2718_canonical(omitted.enveloped_tx.as_ref().unwrap()).unwrap();
                assert_eq!(encoded.payer_auth(), &payer_auth);
                let explicit = simulation_eip8430_tx_env(
                    body.clone(),
                    Some(Address::ZERO),
                    None,
                    Some(&payer_auth),
                )
                .unwrap();
                let recovered =
                    SignedEip8430::recover_open_payer(&body, Address::ZERO, &payer_auth).unwrap();
                assert_eq!(
                    explicit.validate_eip8430_input(RpcSimulation).unwrap(),
                    (Address::ZERO, Eip8430SimulationPayer::Known(recovered))
                );
            }
            let signed_payer =
                simulation_eip8430_tx_env(body.clone(), Some(sender), None, Some(&payer_auth))
                    .unwrap();
            assert_eq!(
                signed_payer.validate_eip8430_input(RpcSimulation).unwrap(),
                (sender, Eip8430SimulationPayer::Known(payer))
            );
            if body.sender.is_some() {
                assert!(matches!(
                    simulation_eip8430_tx_env(body, Some(Address::ZERO), None, None),
                    Err(Eip8430InputError::CallerMismatch)
                ));
            }
        }
    }
}
