//! EIP-8430 gas refunds and Mantle fee distribution.
use super::{Eip8430SimulationPayer, body, internal};
use crate::{
    Eip8430ExecutionMode, L1BlockInfo, OpSpecId, OpTransactionError,
    api::exec::OpContextTr,
    constants::{BASE_FEE_RECIPIENT, L1_FEE_RECIPIENT, OPERATOR_FEE_RECIPIENT},
    transaction::{Eip8430TxParts, OpTxTr},
};
use op_alloy_consensus::EIP8430_TX_TYPE_ID;
use revm::{
    context_interface::{Block, Cfg, Database, JournalTr, Transaction},
    interpreter::Gas,
    primitives::{Address, U256},
};

pub(super) fn charged_payer(
    payer: Eip8430SimulationPayer,
    mode: Eip8430ExecutionMode,
    disable_charge: bool,
) -> Option<Address> {
    match payer {
        Eip8430SimulationPayer::Known(payer) if !(mode.is_rpc_simulation() && disable_charge) => {
            Some(payer)
        }
        _ => None,
    }
}

/// Use the same L1 fee for maximum liability, precharge and vault settlement.
pub(super) fn l1_data_fee(
    chain: &mut L1BlockInfo,
    tx: &impl OpTxTr,
    spec: OpSpecId,
    mode: Eip8430ExecutionMode,
) -> Result<U256, OpTransactionError> {
    let raw = tx.enveloped_tx().ok_or(OpTransactionError::MissingEnvelopedTx)?;
    if mode == Eip8430ExecutionMode::RpcSimulateV1 &&
        matches!(tx.eip8430_input(), Some(Eip8430TxParts::Simulation { .. }))
    {
        return Ok(U256::ZERO);
    }
    Ok(chain.calculate_tx_l1_cost(raw, spec))
}

/// Cap the signed refund against sender gas before applying the sender floor.
pub(in crate::handler) fn cap_refund(
    tx: &impl OpTxTr,
    gas: &mut Gas,
) -> Result<(), OpTransactionError> {
    let gross = gas
        .total_gas_spent()
        .checked_sub(body(tx)?.payer.auth_cost())
        .ok_or_else(|| internal("EIP-8430 gas spent below payer authentication cost"))?;
    gas.set_refund(gas.refunded().clamp(0, (gross / 5) as i64));
    Ok(())
}

/// revm has applied the floor to the aggregate frame before this hook.
pub(in crate::handler) fn settle<CTX: OpContextTr, E>(
    ctx: &mut CTX,
    gas: &Gas,
    mode: Eip8430ExecutionMode,
) -> Result<(), E>
where
    E: From<OpTransactionError> + From<<CTX::Db as Database>::Error>,
{
    let (block, tx, cfg, journal, chain, _) = ctx.all_mut();
    let state =
        chain.eip8430.as_ref().ok_or_else(|| internal("missing EIP-8430 settlement state"))?;
    let Some(payer) = charged_payer(state.payer, mode, cfg.is_fee_charge_disabled()) else {
        return Ok(());
    };
    let used = gas.used();
    let price = tx.effective_gas_price(block.basefee().into());
    // A simulation may explicitly relax the base fee check.
    let base = price.min(u128::from(block.basefee()));
    let units = U256::from(used);
    let operator = chain.operator_fee_charge(&[EIP8430_TX_TYPE_ID], units);
    let operator_limit = chain.operator_fee_charge(&[EIP8430_TX_TYPE_ID], U256::from(gas.limit()));
    let l1 = l1_data_fee(chain, tx, cfg.spec(), mode)?;
    // The validated precharge bounds each amount, including the combined refund.
    let refund = U256::from(gas.limit() - used) * U256::from(price) + (operator_limit - operator);
    for (address, amount) in [
        (payer, refund),
        (block.beneficiary(), units * U256::from(price - base)),
        (BASE_FEE_RECIPIENT, units * U256::from(base)),
        (L1_FEE_RECIPIENT, l1),
        (OPERATOR_FEE_RECIPIENT, operator),
    ] {
        if !amount.is_zero() {
            journal.balance_incr(address, amount)?;
        }
    }
    Ok(())
}
