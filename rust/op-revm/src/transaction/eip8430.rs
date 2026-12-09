//! Native AA execution input binding shared by the handler and transaction converters.
use super::{Eip8430SimulationPayer, Eip8430TxParts, OpTxTr};
use crate::Eip8430ExecutionMode;
use alloy_eips::{Encodable2718, Typed2718};
use op_alloy_consensus::transaction::eip8430::AuthorizedEip8430;
use revm::{
    context::TxEnv,
    primitives::{Address, Bytes, TxKind, U256},
};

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
    Authorization(#[from] op_alloy_consensus::transaction::eip8430::AuthorizationError),
    /// Effective gas is unrepresentable.
    #[error(transparent)]
    Protocol(#[from] op_alloy_consensus::transaction::eip8430::ProtocolError),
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

/// Projects the signed body fields into the canonical EVM transaction environment.
pub fn eip8430_base_env(body: &op_alloy_consensus::TxEip8430, caller: Address) -> TxEnv {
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

fn check_environment(
    tx: &impl OpTxTr,
    body: &op_alloy_consensus::TxEip8430,
    sender: Address,
) -> Result<(), Eip8430InputError> {
    body.effective_gas_limit()?;
    let expected = eip8430_base_env(body, sender);
    if tx.tx_type() != expected.tx_type ||
        tx.caller() != sender ||
        tx.chain_id() != expected.chain_id ||
        tx.nonce() != expected.nonce ||
        tx.gas_limit() != expected.gas_limit ||
        tx.gas_price() != expected.gas_price ||
        tx.max_fee_per_gas() != expected.gas_price ||
        tx.max_priority_fee_per_gas() != expected.gas_priority_fee ||
        tx.kind() != expected.kind ||
        tx.value() != expected.value ||
        tx.input() != &expected.data ||
        tx.access_list().is_some_and(|mut list| list.next().is_some()) ||
        !tx.blob_versioned_hashes().is_empty() ||
        tx.max_fee_per_blob_gas() != expected.max_fee_per_blob_gas ||
        tx.authorization_list_len() != 0 ||
        !tx.has_empty_eip8430_deposit_fields()
    {
        return Err(Eip8430InputError::EnvironmentMismatch);
    }
    Ok(())
}

/// Authenticates both signatures and binds the result to the exact transaction being charged.
pub fn validate_signed_eip8430(
    tx: &impl OpTxTr,
) -> Result<AuthorizedEip8430<'_>, Eip8430InputError> {
    let (Some(Eip8430TxParts::Signed(signed)), Some(raw)) = (tx.eip8430_input(), tx.enveloped_tx())
    else {
        return Err(Eip8430InputError::MissingSignedInput);
    };
    if signed.encoded_2718().as_slice() != raw.as_ref() {
        return Err(Eip8430InputError::RawMismatch);
    }
    #[cfg(test)]
    authorization_count::STRICT.with(|count| count.set(count.get() + 1));
    let authorized = signed.authorize()?;
    if tx.caller() != authorized.sender() {
        return Err(Eip8430InputError::CallerMismatch);
    }
    check_environment(tx, signed.body(), authorized.sender())?;
    Ok(authorized)
}

/// Binds a signed or simulated transaction to its execution context.
pub fn validate_eip8430_input(
    tx: &impl OpTxTr,
    mode: Eip8430ExecutionMode,
) -> Result<(Address, Eip8430SimulationPayer), Eip8430InputError> {
    match tx.eip8430_input() {
        Some(Eip8430TxParts::Simulation { body, sender, payer }) => {
            if mode != Eip8430ExecutionMode::RpcSimulation {
                return Err(Eip8430InputError::SimulationOnly);
            }
            if tx.enveloped_tx().is_none() {
                return Err(Eip8430InputError::EnvironmentMismatch);
            }
            check_environment(tx, body, *sender)?;
            Ok((*sender, *payer))
        }
        _ => {
            let auth = validate_signed_eip8430(tx)?;
            Ok((auth.sender(), Eip8430SimulationPayer::Known(auth.payer())))
        }
    }
}

#[cfg(test)]
pub(crate) mod authorization_count {
    extern crate std as test_std;
    test_std::thread_local! {
        pub(crate) static STRICT: core::cell::Cell<usize> = const { core::cell::Cell::new(0) };
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{DefaultOp, OpBuilder, OpEvm, OpSpecId, OpTransaction, OpTransactionError};
    use revm::{
        Context, ExecuteEvm,
        context_interface::result::EVMError,
        inspector::{InspectEvm, NoOpInspector},
    };
    use std::sync::Arc;

    #[test]
    fn simulation_is_bound_to_the_entry_point_and_the_mantle_fork() {
        let body = op_alloy_consensus::TxEip8430 {
            chain_id: 1,
            gas_limit: 100_000,
            payer: op_alloy_consensus::transaction::eip8430::Payer::Open,
            ..Default::default()
        };
        let tx = OpTransaction {
            base: eip8430_base_env(&body, Address::ZERO),
            eip8430: Some(Arc::new(Eip8430TxParts::Simulation {
                body,
                sender: Address::ZERO,
                payer: Eip8430SimulationPayer::Unspecified,
            })),
            enveloped_tx: Some(Bytes::from_static(&[0x79])),
            deposit: Default::default(),
        };
        let context = |spec| {
            Context::op().modify_cfg_chained(|cfg| cfg.set_spec_and_mainnet_gas_params(spec))
        };
        for spec in [OpSpecId::ARSIA, OpSpecId::KARST, OpSpecId::LAGOON] {
            let mut evm = context(spec).build_op();
            assert_eq!(
                evm.transact_one(tx.clone()).unwrap_err(),
                EVMError::Transaction(OpTransactionError::NativeAaNotActive)
            );
        }
        let mut evm =
            context(OpSpecId::MANTLE_EIP8430_UPGRADE).build_op_with_inspector(NoOpInspector {});
        let expected = EVMError::Transaction(OpTransactionError::InvalidEip8430Input(
            std::string::ToString::to_string(&Eip8430InputError::SimulationOnly),
        ));
        assert_eq!(evm.transact_one(tx.clone()).unwrap_err(), expected);
        assert_eq!(evm.inspect_one_tx(tx.clone()).unwrap_err(), expected);
        authorization_count::STRICT.with(|count| count.set(0));
        let mut sim =
            OpEvm::new_rpc_simulation(context(OpSpecId::MANTLE_EIP8430_UPGRADE), NoOpInspector {});
        // Both RPC simulation paths accept the unsigned input.
        assert!(sim.transact_one(tx.clone()).unwrap().is_success());
        let _ = sim.finalize();
        assert!(sim.inspect_one_tx(tx).unwrap().is_success());
        assert_eq!(sim.replay().unwrap_err(), expected);
        authorization_count::STRICT.with(|count| assert_eq!(count.get(), 0));
    }
}
