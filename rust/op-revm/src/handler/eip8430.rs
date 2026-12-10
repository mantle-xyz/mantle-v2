//! Validation and journaled protocol transitions before the first EIP-8430 phase.
pub(super) mod fees;
pub(super) mod phases;
mod trace;
use crate::{
    Eip8430ExecutionMode, L1BlockInfo, OpTransactionError,
    api::exec::OpContextTr,
    constants::GAS_ORACLE_CONTRACT,
    transaction::{
        Eip8430SimulationPayer, Eip8430TxParts, OpTxTr, eip8430::validate_eip8430_input,
    },
};
use op_alloy_consensus::{
    EIP8430_TX_TYPE_ID, TxEip8430,
    transaction::eip8430::{AccountChange, NonceMode, ProtocolError, nonce_manager as manager},
};
use revm::{
    bytecode::Bytecode,
    context::journaled_state::account::JournaledAccountTr,
    context_interface::{
        Block, Cfg, Database, JournalTr, Transaction,
        result::{InvalidHeader, InvalidTransaction},
    },
    interpreter::InitialAndFloorGas,
    primitives::{Address, B256, U256},
};
use std::{boxed::Box, string::ToString};

use crate::precompiles::eip8430::{PAYER_SLOT, SENDER_SLOT, TX_CONTEXT};

/// Metadata produced by a single completed native execution.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Eip8430ExecutionOutcome {
    /// Leading call phases that committed.
    pub committed_phases: u64,
    /// Resolved gas payer, including the RPC placeholder for an unspecified payer.
    pub payer: Address,
    /// Hash of the verified envelope. Unsigned RPC simulations have no transaction hash.
    pub transaction_hash: Option<B256>,
}

pub(super) fn finish<CTX: OpContextTr>(
    ctx: &mut CTX,
    success: bool,
) -> Result<Option<Eip8430ExecutionOutcome>, &'static str> {
    use alloy_eips::Encodable2718;
    let (_, tx, _, _, chain, _) = ctx.all_mut();
    let state = chain.eip8430.take();
    if tx.tx_type() != EIP8430_TX_TYPE_ID {
        return Ok(None);
    }
    let state = state.ok_or("missing EIP-8430 execution state")?;
    let committed_phases =
        state.committed_phases.ok_or("missing EIP-8430 committed phase count")?;
    let (body, transaction_hash) = match tx.eip8430_input() {
        Some(Eip8430TxParts::Signed(signed)) => (signed.body(), Some(signed.trie_hash())),
        Some(Eip8430TxParts::Simulation { body, .. }) => (body, None),
        None => return Err("missing EIP-8430 input at execution finish"),
    };
    op_alloy_consensus::Eip8430CommittedPhasesError::check(
        committed_phases,
        body.calls.len(),
        success,
    )
    .map_err(|_| "inconsistent EIP-8430 phase count and execution status")?;
    Ok(Some(Eip8430ExecutionOutcome {
        committed_phases,
        payer: state.payer.address(),
        transaction_hash,
    }))
}

/// Transaction-local values shared by the EIP-8430 handler hooks.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Eip8430TxState {
    sender: Address,
    payer: Eip8430SimulationPayer,
    mode: NonceMode,
    now_ms: u64,
    nonce: Option<NonceUpdate>,
    /// Number of phases committed by this execution, available until transaction cleanup.
    pub committed_phases: Option<u64>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum NonceUpdate {
    Account(u64),
    Lane { slot: B256, next: u64 },
    Replay { id: B256, old_id: B256, index: u64, expiry: u64 },
}

/// A broken handler invariant, as opposed to a rejected request.
fn internal(reason: &str) -> OpTransactionError {
    OpTransactionError::Eip8430Internal(reason.to_string())
}

fn replay_rejected(reason: &str) -> OpTransactionError {
    OpTransactionError::Eip8430ReplayRejected(reason.to_string())
}

fn body(tx: &impl OpTxTr) -> Result<&TxEip8430, OpTransactionError> {
    match tx.eip8430_input() {
        Some(Eip8430TxParts::Signed(tx)) => Ok(tx.body()),
        Some(Eip8430TxParts::Simulation { body, .. }) => Ok(body),
        None => Err(internal("missing EIP-8430 input")),
    }
}

pub(super) fn validate_env<CTX: OpContextTr, E: From<OpTransactionError> + From<InvalidHeader>>(
    ctx: &mut CTX,
    execution: Eip8430ExecutionMode,
) -> Result<(), E> {
    let (block, tx, cfg, _, chain, _) = ctx.all_mut();
    // MantleEIP8430Upgrade inherits the post-Merge and Cancun block environment requirements.
    if block.prevrandao().is_none() {
        return Err(InvalidHeader::PrevrandaoNotSet.into());
    }
    if block.blob_excess_gas_and_price().is_none() {
        return Err(InvalidHeader::ExcessBlobGasNotSet.into());
    }
    let (sender, payer) =
        validate_eip8430_input(tx, execution).map_err(OpTransactionError::from)?;
    let body = body(tx)?;
    let mode = body.validate_chain_and_nonce(cfg.chain_id()).map_err(OpTransactionError::from)?;
    let now_ms = u64::try_from(block.timestamp())
        .ok()
        .and_then(|sec| sec.checked_mul(1000))
        .ok_or(OpTransactionError::Eip8430OutsideValidityWindow)?;
    if !body.valid_at_ms(now_ms) {
        return Err(OpTransactionError::Eip8430OutsideValidityWindow.into());
    }
    let simulation = execution.is_rpc_simulation();
    body.validate_block_fees(if simulation && cfg.is_base_fee_check_disabled() {
        0
    } else {
        block.basefee()
    })
    .map_err(OpTransactionError::from)?;
    if !(simulation && cfg.is_block_gas_limit_disabled()) && tx.gas_limit() > block.gas_limit() {
        return Err(
            OpTransactionError::Base(InvalidTransaction::CallerGasLimitMoreThanBlock).into()
        );
    }
    chain.eip8430 =
        Some(Eip8430TxState { sender, payer, mode, now_ms, nonce: None, committed_phases: None });
    Ok(())
}

pub(super) fn initial_gas<CTX: OpContextTr, E>(ctx: &mut CTX) -> Result<InitialAndFloorGas, E>
where
    E: From<OpTransactionError> + From<<CTX::Db as Database>::Error>,
{
    let (block, tx, cfg, journal, chain, _) = ctx.all_mut();
    let body = body(tx)?;
    let gas = body.validate_gas_limit(tx.caller()).map_err(OpTransactionError::from)?;
    if chain.l2_block != Some(block.number()) {
        let mut fresh = L1BlockInfo::fetch_for_execution(journal, block.number(), cfg.spec())?;
        fresh.eip8430 = chain.eip8430.take();
        *chain = fresh;
    }
    if body.calls.iter().flatten().any(|call| call.to == GAS_ORACLE_CONTRACT) {
        chain.reset_l2_block();
    }
    // Each sender component fits in the validated wire limit and E fits in u64.
    Ok(InitialAndFloorGas::new(
        gas.sender_intrinsic + gas.payer_auth,
        gas.sender_floor + gas.payer_auth,
    ))
}

fn next_sequence(current: u64, sequence: u64, check: bool) -> Result<u64, OpTransactionError> {
    if check && sequence != current {
        return Err(if sequence < current {
            InvalidTransaction::NonceTooLow { tx: sequence, state: current }
        } else {
            InvalidTransaction::NonceTooHigh { tx: sequence, state: current }
        }
        .into());
    }
    current.checked_add(1).ok_or_else(|| ProtocolError::SequenceSaturated.into())
}

fn prepare_nonce<J: JournalTr, E>(
    journal: &mut J,
    state: &Eip8430TxState,
    body: &TxEip8430,
    account_nonce: u64,
    check: bool,
) -> Result<NonceUpdate, E>
where
    E: From<OpTransactionError> + From<<J::Database as Database>::Error>,
{
    if state.mode == NonceMode::Account {
        return Ok(NonceUpdate::Account(next_sequence(account_nonce, body.nonce_sequence, check)?));
    }
    journal.load_account(manager::ADDRESS)?;
    let mut read = |slot: B256| journal.sload(manager::ADDRESS, slot.into()).map(|v| v.data);
    if let NonceMode::Lane(key) = state.mode {
        let slot = manager::nonce_slot(state.sender, key);
        let current = u64::try_from(read(slot)?)
            .map_err(|_| OpTransactionError::from(ProtocolError::SequenceSaturated))?;
        return Ok(NonceUpdate::Lane {
            slot,
            next: next_sequence(current, body.nonce_sequence, check)?,
        });
    }
    let id = body
        .replay_id(state.sender)
        .filter(|id| !id.is_zero())
        .ok_or_else(|| replay_rejected("invalid EIP-8430 replay ID"))?;
    let now = U256::from(state.now_ms);
    if read(manager::seen_slot(id))? > now {
        return Err(replay_rejected("unexpired EIP-8430 replay ID").into());
    }
    let pointer = read(manager::POINTER_SLOT)?;
    let index = if pointer < U256::from(manager::RING_CAPACITY) { pointer.to::<u64>() } else { 0 };
    let old_id = B256::from(read(manager::ring_slot(index))?);
    if !old_id.is_zero() && read(manager::seen_slot(old_id))? > now {
        return Err(replay_rejected("EIP-8430 replay ring entry is still live").into());
    }
    Ok(NonceUpdate::Replay { id, old_id, index, expiry: body.valid_before_ms() })
}

pub(super) fn precharge<CTX: OpContextTr, E>(
    ctx: &mut CTX,
    execution: Eip8430ExecutionMode,
) -> Result<(), E>
where
    E: From<OpTransactionError> + From<<CTX::Db as Database>::Error>,
{
    let (block, tx, cfg, journal, chain, _) = ctx.all_mut();
    let body = body(tx)?;
    let state = chain.eip8430.as_ref().ok_or_else(|| internal("missing EIP-8430 authorization"))?;
    let sender = state.sender;
    let payer = state.payer;
    let simulation = execution.is_rpc_simulation();
    let account_nonce = if body.account_changes.is_empty() {
        journal.load_account(sender)?.data.info.nonce
    } else {
        let account = journal.load_account_with_code_mut(sender)?.data;
        if account.code().is_some_and(|code| !code.is_empty() && !code.is_eip7702()) {
            return Err(OpTransactionError::Eip8430DelegationRule(
                "EIP-8430 delegation requires empty or delegated sender code".to_string(),
            )
            .into());
        }
        account.nonce()
    };
    let nonce = prepare_nonce::<_, E>(
        journal,
        state,
        body,
        account_nonce,
        !(simulation && cfg.is_nonce_check_disabled()),
    )?;
    // The sender and resolved payer are warm before calls, including fee-free simulations.
    let mut account = journal.load_account_mut(payer.address())?.data;
    if fees::charged_payer(payer, execution, cfg.is_fee_charge_disabled()).is_some() {
        let gas = U256::from(tx.gas_limit());
        let l1 = fees::l1_data_fee(chain, tx, cfg.spec(), execution)?;
        let operator = chain.operator_fee_charge(&[EIP8430_TX_TYPE_ID], gas);
        let maximum = body.max_payer_cost(l1, operator).map_err(OpTransactionError::from)?;
        let balance = *account.balance();
        if balance < maximum {
            return Err(OpTransactionError::Base(InvalidTransaction::LackOfFundForMaxFee {
                fee: Box::new(maximum),
                balance: Box::new(balance),
            })
            .into());
        }
        // price <= cap and max_payer_cost checked the sum above.
        let debit =
            gas * U256::from(tx.effective_gas_price(block.basefee().into())) + l1 + operator;
        if !debit.is_zero() {
            account.set_balance(balance - debit);
        }
    }
    chain.eip8430.as_mut().expect("validated EIP-8430 state").nonce = Some(nonce);
    Ok(())
}

pub(super) fn apply<CTX: OpContextTr, E>(ctx: &mut CTX) -> Result<(), E>
where
    E: From<OpTransactionError> + From<<CTX::Db as Database>::Error>,
{
    let (_, tx, _, journal, chain, _) = ctx.all_mut();
    let state = chain.eip8430.as_mut().ok_or_else(|| internal("missing EIP-8430 authorization"))?;
    let nonce = state.nonce.take().ok_or_else(|| internal("missing EIP-8430 nonce transition"))?;
    let body = body(tx)?;
    journal.tstore(TX_CONTEXT, SENDER_SLOT, state.sender.into_word().into());
    journal.tstore(TX_CONTEXT, PAYER_SLOT, state.payer.address().into_word().into());
    if let Some(AccountChange::Delegation { target }) = body.account_changes.first() {
        journal.set_code(
            state.sender,
            if target.is_zero() { Bytecode::default() } else { Bytecode::new_eip7702(*target) },
        );
    }
    let mut write = |slot: B256, value| {
        journal.touch_account(manager::ADDRESS);
        journal.sstore(manager::ADDRESS, slot.into(), value)
    };
    match nonce {
        NonceUpdate::Lane { slot, next } => {
            write(slot, U256::from(next))?;
        }
        NonceUpdate::Replay { id, old_id, index, expiry } => {
            if !old_id.is_zero() {
                write(manager::seen_slot(old_id), U256::ZERO)?;
            }
            write(manager::ring_slot(index), id.into())?;
            write(manager::seen_slot(id), U256::from(expiry))?;
            write(manager::POINTER_SLOT, U256::from((index + 1) % manager::RING_CAPACITY))?;
        }
        NonceUpdate::Account(next) => journal.load_account_mut(state.sender)?.data.set_nonce(next),
    }
    Ok(())
}

#[cfg(test)]
mod tests;
