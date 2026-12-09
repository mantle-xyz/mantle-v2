//! `MantleAA` pre-block state changes.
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
