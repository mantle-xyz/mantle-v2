//! `MantleEIP8430Upgrade` pre-block state changes and candidate validation.
use alloy_evm::Database;
use op_revm::precompiles::eip8430::NONCE_MANAGER;
use revm::{
    DatabaseCommit,
    primitives::{Bytes, HashMap},
    state::{Account, Bytecode},
};

pub(super) fn ensure_nonce_manager<DB: Database + DatabaseCommit>(
    db: &mut DB,
) -> Result<(), DB::Error> {
    let mut account = Account::from(db.basic(NONCE_MANAGER)?.unwrap_or_default());
    if !account.info.is_code_hash_empty_or_zero() {
        return Ok(());
    }
    let code = Bytecode::new_legacy(Bytes::from_static(&[0xef]));
    account.info.code_hash = code.hash_slow();
    account.info.code = Some(code);
    account.mark_touch();
    let mut changes = HashMap::default();
    changes.insert(NONCE_MANAGER, account);
    db.commit(changes);
    Ok(())
}

/// A simulated block pairs the normalized execution input with the RPC's placeholder
/// envelope via `(tx_env, recovered_candidate)`. Its signatures are never used as authority.
pub(super) fn validate_simulation_candidate(
    parts: Option<&op_revm::transaction::Eip8430TxParts>,
    native: Option<&op_alloy::consensus::SignedEip8430>,
    signer: alloy_primitives::Address,
    mode: op_revm::Eip8430ExecutionMode,
) -> Result<Option<alloy_primitives::Address>, alloy_evm::block::BlockExecutionError> {
    use alloy_evm::block::BlockExecutionError;
    let Some(op_revm::transaction::Eip8430TxParts::Simulation { body, sender, payer }) = parts
    else {
        return Ok(None);
    };
    if !mode.is_rpc_simulation() {
        return Err(BlockExecutionError::msg(
            "unsigned EIP-8430 candidate requires RPC simulation",
        ));
    }
    if signer != *sender || native.is_none_or(|candidate| candidate.body() != body) {
        return Err(BlockExecutionError::msg(
            "EIP-8430 simulation input does not match its candidate",
        ));
    }
    Ok(Some(payer.address()))
}

pub(super) fn validate_candidate(
    ty: u8,
    native: Option<&op_alloy::consensus::SignedEip8430>,
    simulation_payer: Option<alloy_primitives::Address>,
    outcome: Option<&op_revm::handler::eip8430::Eip8430ExecutionOutcome>,
    success: bool,
) -> Result<(), alloy_evm::block::BlockExecutionError> {
    use alloy_eips::Encodable2718;
    use alloy_evm::block::BlockExecutionError;
    use op_alloy::consensus::EIP8430_TX_TYPE_ID;
    if ty == EIP8430_TX_TYPE_ID {
        let outcome = outcome.ok_or_else(|| {
            BlockExecutionError::msg("AA execution result lacks committed phase count")
        })?;
        let signed = native.ok_or_else(|| BlockExecutionError::msg("missing EIP-8430 envelope"))?;
        let matches_candidate = match simulation_payer {
            Some(payer) => outcome.transaction_hash.is_none() && outcome.payer == payer,
            None => outcome.transaction_hash == Some(signed.trie_hash()),
        };
        if !matches_candidate {
            return Err(BlockExecutionError::msg(
                "AA execution result belongs to a different transaction",
            ));
        }
        op_alloy::consensus::Eip8430CommittedPhasesError::check(
            outcome.committed_phases,
            signed.body().calls.len(),
            success,
        )
        .map_err(BlockExecutionError::other)?;
    } else if outcome.is_some() {
        return Err(BlockExecutionError::msg("unexpected AA execution result"));
    }
    Ok(())
}
