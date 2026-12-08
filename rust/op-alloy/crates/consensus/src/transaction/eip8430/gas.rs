//! Intrinsic gas and calldata floor for EIP-8430.

use super::{Payer, ProtocolError, TxEip8430};
use alloc::vec::Vec;
use alloy_primitives::{Address, U256};

/// Sender and payer costs prior to executing any call phases.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct IntrinsicGas {
    /// Base transaction gas.
    pub base: u64,
    /// Authentication of the sender.
    pub sender_auth: u64,
    /// Separately reserved payer authentication.
    pub payer_auth: u64,
    /// First actual call targeting an account other than the sender.
    pub first_call: u64,
    /// Sender account access for open and third-party payments.
    pub sender_account: u64,
    /// Nonzero transfers to an account other than the sender.
    pub value_transfer: u64,
    /// Additional storage cost of the selected nonce mode.
    pub nonce_key: u64,
    /// Delegation changes.
    pub account_changes: u64,
    /// Metered payload at 4 gas per token.
    pub payload: u64,
    /// Metered payload at 10 gas per token.
    pub payload_floor: u64,
    /// Intrinsic cost charged against the sender's wire budget.
    pub sender_intrinsic: u64,
    /// Minimum charged gas for the sender.
    pub sender_floor: u64,
}

impl TxEip8430 {
    /// Computes the intrinsic cost and floor using the resolved sender.
    pub fn intrinsic_gas(&self, sender: Address) -> Result<IntrinsicGas, ProtocolError> {
        let mut encoded = Vec::new();
        self.encode_payload(&mut encoded);
        // Intermediate arithmetic uses u128: the input and call counts are bounded by usize.
        let nonzero = encoded.iter().filter(|&&byte| byte != 0).count() as u128;
        let tokens = encoded.len() as u128 + 3 * nonzero;
        let calls = self.calls.iter().flatten();
        let first_call =
            if calls.clone().next().is_some_and(|call| call.to != sender) { 2600 } else { 0 };
        let sender_account = match self.payer {
            Payer::SelfPay => 0,
            Payer::Named(named) if named.address() == sender => 0,
            _ => 2600,
        };
        let transfers = calls.filter(|call| !call.value.is_zero() && call.to != sender).count();
        let value_transfer = transfers as u128 * 6000;
        let nonce_key = match self.nonce_key {
            U256::ZERO => 0,
            U256::MAX => 13000,
            _ if self.nonce_sequence == 0 => 22100,
            _ => 5000,
        };
        let account_changes = if self.account_changes.is_empty() { 0 } else { 4600 };
        let base = 12000;
        let sender_auth = 5100;
        let common = u128::from(base + sender_auth + first_call + sender_account) + value_transfer;
        let narrow = |n| u64::try_from(n).map_err(|_| ProtocolError::Overflow);
        Ok(IntrinsicGas {
            base,
            sender_auth,
            payer_auth: self.payer.auth_cost(),
            first_call,
            sender_account,
            value_transfer: narrow(value_transfer)?,
            nonce_key,
            account_changes,
            payload: narrow(4 * tokens)?,
            payload_floor: narrow(10 * tokens)?,
            sender_intrinsic: narrow(
                common + 4 * tokens + u128::from(nonce_key + account_changes),
            )?,
            sender_floor: narrow(common + 10 * tokens)?,
        })
    }

    /// Validates both the wire budget and the representability of the full execution gas limit.
    pub fn validate_gas_limit(&self, sender: Address) -> Result<IntrinsicGas, ProtocolError> {
        self.effective_gas_limit()?;
        let gas = self.intrinsic_gas(sender)?;
        let required = gas.sender_intrinsic.max(gas.sender_floor);
        if self.gas_limit < required {
            return Err(ProtocolError::InsufficientGas { available: self.gas_limit, required });
        }
        Ok(gas)
    }
}
