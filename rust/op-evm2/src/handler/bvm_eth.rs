//! `[MANTLE]` `BVM_ETH`, the ERC-20 token of the ETH bridged to Mantle, whose native token is MNT.
//!
//! Before it executes, a deposit mints its `eth_value` of `BVM_ETH` to its sender, then moves its
//! `eth_tx_value` from the sender to its recipient, as op-geth does and op-revm's
//! `transaction/bvm_eth.rs` mirrors. A zero amount counts as none. The writes go to the storage
//! of the contract without warming it, so execution finds `BVM_ETH` cold, as op-geth leaves it.
use crate::{AsOpTx, OpEvm, constants::BVM_ETH};
use alloy_primitives::{Address, B256, Log, LogData, TxKind, U256, b256, keccak256};
use evm2::registry::HandlerResult;
use op_alloy_consensus::TxDeposit;

/// `keccak256("Mint(address,uint256)")`.
const MINT_TOPIC: B256 =
    b256!("0x0f6798a560793a54c3bcfe86a93cde1e73087d944c0ea20544137d4121396885");
/// `keccak256("Transfer(address,address,uint256)")`.
const TRANSFER_TOPIC: B256 =
    b256!("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef");
/// The slot of the total supply.
const TOTAL_SUPPLY_SLOT: U256 = U256::from_limbs([2, 0, 0, 0]);

/// Mints the `BVM_ETH` of `tx` to `sender`, then moves its `eth_tx_value` to the recipient, which
/// for a creation is the address created at the sender's nonce `nonce`. Returns `false`, having
/// minted, if the sender holds too little to move.
pub(super) fn deposit<X: AsOpTx>(
    host: &mut OpEvm<'_, X>,
    sender: Address,
    tx: &TxDeposit,
    nonce: u64,
) -> HandlerResult<bool> {
    mint(host, sender, tx)?;
    let Some(value) = tx.eth_tx_value.filter(|value| !value.is_zero()) else {
        return Ok(true);
    };
    let recipient = match tx.to {
        TxKind::Call(to) => to,
        TxKind::Create => sender.create(nonce),
    };
    transfer(host, sender, recipient, value)
}

/// Mints the `eth_value` of `tx` to `sender`, with a `Mint` log.
pub(super) fn mint<X: AsOpTx>(
    host: &mut OpEvm<'_, X>,
    sender: Address,
    tx: &TxDeposit,
) -> HandlerResult<()> {
    let value = tx.eth_value;
    if value.is_zero() {
        return Ok(());
    }
    let balance = balance_slot(sender);
    let minted = read(host, balance)?.saturating_add(value);
    write(host, balance, minted)?;
    let supply = read(host, TOTAL_SUPPLY_SLOT)?.saturating_add(value);
    write(host, TOTAL_SUPPLY_SLOT, supply)?;
    host.log(log(&[MINT_TOPIC, sender.into_word()], value));
    Ok(())
}

/// Moves `value` from `from` to `to`, with a `Transfer` log, or returns `false` if `from` holds
/// less. A transfer to the sender itself does nothing, whatever it holds.
fn transfer<X: AsOpTx>(
    host: &mut OpEvm<'_, X>,
    from: Address,
    to: Address,
    value: U256,
) -> HandlerResult<bool> {
    if from == to {
        return Ok(true);
    }
    let (from_slot, to_slot) = (balance_slot(from), balance_slot(to));
    let Some(rest) = read(host, from_slot)?.checked_sub(value) else {
        return Ok(false);
    };
    let received = read(host, to_slot)?.saturating_add(value);
    write(host, from_slot, rest)?;
    write(host, to_slot, received)?;
    host.log(log(&[TRANSFER_TOPIC, from.into_word(), to.into_word()], value));
    Ok(true)
}

/// The slot of the balance of `owner`, `keccak256(abi.encode(owner, 0))`: the token keeps its
/// balances in a mapping at slot 0.
fn balance_slot(owner: Address) -> U256 {
    let mut key = [0u8; 64];
    key[12..32].copy_from_slice(owner.as_slice());
    keccak256(key).into()
}

fn read<X: AsOpTx>(host: &mut OpEvm<'_, X>, slot: U256) -> HandlerResult<U256> {
    Ok(host.state_mut().storage_slot(&BVM_ETH, slot)?.current())
}

fn write<X: AsOpTx>(host: &mut OpEvm<'_, X>, slot: U256, value: U256) -> HandlerResult<()> {
    host.state_mut().storage_slot(&BVM_ETH, slot)?.set(value);
    Ok(())
}

fn log(topics: &[B256], value: U256) -> Log {
    Log {
        address: BVM_ETH,
        data: LogData::new_unchecked(topics.to_vec(), value.to_be_bytes_vec().into()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The slots are op-revm's.
    #[test]
    fn slots_are_op_revms() {
        let owner = Address::repeat_byte(0xab);
        assert_eq!(balance_slot(owner), op_revm::BvmEth::get_balance_slot(owner));
        assert_eq!(TOTAL_SUPPLY_SLOT, op_revm::BvmEth::get_total_supply_slot());
    }

    /// The topics are the event signatures.
    #[test]
    fn topics_are_the_event_signatures() {
        assert_eq!(MINT_TOPIC, keccak256("Mint(address,uint256)"));
        assert_eq!(TRANSFER_TOPIC, keccak256("Transfer(address,address,uint256)"));
    }
}
