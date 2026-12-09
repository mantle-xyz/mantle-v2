//! Stateless nonce, validity-window and fee bounds for native AA transactions.

use super::{Payer, TxEip8430};
use alloy_primitives::U256;

/// The replay-protection mechanism selected by the wire nonce.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum NonceMode {
    /// Standard account sequence.
    Account,
    /// Per-sender sequence in the Nonce Manager.
    Lane(U256),
    /// Nonce Manager replay ID.
    NonceFree,
}

/// Errors in the chain binding, nonce fields or fee bounds.
#[derive(Clone, Copy, Debug, thiserror::Error, PartialEq, Eq)]
pub enum ProtocolError {
    /// The signed chain ID differs from the configured chain.
    #[error("wrong AA chain ID")]
    ChainId,
    /// A nonce-free transaction must sign sequence zero.
    #[error("nonzero nonce-free AA sequence")]
    NonceFreeSequence,
    /// An account or lane sequence must be incrementable upon inclusion.
    #[error("AA nonce sequence is saturated")]
    SequenceSaturated,
    /// A nonce-free transaction must specify its expiry.
    #[error("missing nonce-free AA expiry")]
    MissingExpiry,
    /// Only account nonces may carry delegation changes.
    #[error("AA delegation requires the account nonce")]
    DelegationNonce,
    /// The signed priority fee exceeds the total fee cap.
    #[error("AA priority fee exceeds fee cap")]
    TipAboveFeeCap,
    /// The fee cap cannot cover this block's base fee.
    #[error("AA fee cap below block base fee")]
    FeeCapBelowBaseFee,
    /// The wire budget cannot cover the intrinsic gas or the calldata floor.
    #[error("AA sender gas limit {available} below required {required}")]
    InsufficientGas {
        /// Signed sender gas budget.
        available: u64,
        /// Larger of the sender intrinsic cost and floor.
        required: u64,
    },
    /// The effective gas limit or maximum payment exceeds the representable range.
    #[error("AA fee or gas limit overflow")]
    Overflow,
}

/// Errors from the fee portion of mempool admission.
#[derive(Clone, Copy, Debug, thiserror::Error, PartialEq, Eq)]
pub enum PoolFeeError {
    /// The signed fee fields violate the common protocol rule.
    #[error(transparent)]
    Protocol(#[from] ProtocolError),
    /// Pool policy requires a positive fee cap.
    #[error("AA zero maximum fee")]
    ZeroMaxFee,
}

/// Classifies the full-width key and checks the sequence for the selected nonce mode.
pub const fn classify_nonce(key: U256, sequence: u64) -> Result<NonceMode, ProtocolError> {
    match key {
        U256::MAX if sequence != 0 => Err(ProtocolError::NonceFreeSequence),
        U256::MAX => Ok(NonceMode::NonceFree),
        _ if sequence == u64::MAX => Err(ProtocolError::SequenceSaturated),
        U256::ZERO => Ok(NonceMode::Account),
        lane => Ok(NonceMode::Lane(lane)),
    }
}

/// Raw timestamps below 10^11 denote seconds, otherwise they denote milliseconds.
const fn milliseconds(raw: u64) -> u64 {
    if raw < 100_000_000_000 { raw * 1000 } else { raw }
}

impl TxEip8430 {
    /// Checks the chain binding and static nonce invariants, independently of chain state.
    pub fn validate_chain_and_nonce(&self, chain_id: u64) -> Result<NonceMode, ProtocolError> {
        if self.chain_id != chain_id {
            return Err(ProtocolError::ChainId);
        }
        let mode = classify_nonce(self.nonce_key, self.nonce_sequence)?;
        if mode != NonceMode::Account && !self.account_changes.is_empty() {
            return Err(ProtocolError::DelegationNonce);
        }
        if mode == NonceMode::NonceFree && self.valid_before == 0 {
            return Err(ProtocolError::MissingExpiry);
        }
        Ok(mode)
    }

    /// Normalized expiration stored in the nonce-free replay ring.
    pub const fn valid_before_ms(&self) -> u64 {
        milliseconds(self.valid_before)
    }

    /// Checks the consensus window at a millisecond timestamp.
    pub fn valid_at_ms(&self, now_ms: u64) -> bool {
        let end = self.valid_before_ms();
        if now_ms < milliseconds(self.valid_after) {
            return false;
        }
        if self.nonce_key == U256::MAX {
            return end
                .checked_sub(now_ms)
                .is_some_and(|remaining| (1..=30_000).contains(&remaining));
        }
        end == 0 || now_ms <= end
    }

    /// Checks the time portion of mempool admission, including the shorter nonce-free window.
    pub fn admissible_at_ms(&self, now_ms: u64) -> bool {
        self.valid_at_ms(now_ms) &&
            (self.nonce_key != U256::MAX || milliseconds(self.valid_before) - now_ms <= 20_000)
    }

    const fn validate_fees(&self) -> Result<(), ProtocolError> {
        if self.max_priority_fee_per_gas > self.max_fee_per_gas {
            return Err(ProtocolError::TipAboveFeeCap);
        }
        Ok(())
    }

    /// Checks the signed fee caps against the base fee of the execution block.
    pub fn validate_block_fees(&self, base_fee: u64) -> Result<(), ProtocolError> {
        self.validate_fees()?;
        if self.max_fee_per_gas < u128::from(base_fee) {
            return Err(ProtocolError::FeeCapBelowBaseFee);
        }
        Ok(())
    }

    /// Checks static fee caps and the pool's positive fee cap policy.
    pub fn validate_pool_fees(&self) -> Result<(), PoolFeeError> {
        self.validate_fees()?;
        if self.max_fee_per_gas == 0 {
            return Err(PoolFeeError::ZeroMaxFee);
        }
        Ok(())
    }

    /// Gas budget signed by the sender plus the separate payer authentication cost.
    pub fn effective_gas_limit(&self) -> Result<u64, ProtocolError> {
        self.gas_limit.checked_add(self.payer.auth_cost()).ok_or(ProtocolError::Overflow)
    }

    /// Payment bound using L1 and operator fee bounds supplied by the same fork context.
    pub fn max_payer_cost(
        &self,
        l1_bound: U256,
        operator_bound: U256,
    ) -> Result<U256, ProtocolError> {
        let l2 = U256::from(self.effective_gas_limit()?) * U256::from(self.max_fee_per_gas);
        l2.checked_add(l1_bound)
            .and_then(|total| total.checked_add(operator_bound))
            .ok_or(ProtocolError::Overflow)
    }
}

impl Payer {
    /// Additional gas reserved for explicit payer authentication.
    pub const fn auth_cost(self) -> u64 {
        match self {
            Self::SelfPay => 0,
            Self::Open | Self::Named(_) => 5_100,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn sequence_upper_bound_depends_on_nonce_mode() {
        for (key, mode) in
            [(U256::ZERO, NonceMode::Account), (U256::from(7), NonceMode::Lane(U256::from(7)))]
        {
            let mut tx =
                TxEip8430 { nonce_key: key, nonce_sequence: u64::MAX - 1, ..Default::default() };
            assert_eq!(tx.validate_chain_and_nonce(tx.chain_id), Ok(mode));
            tx.nonce_sequence = u64::MAX;
            assert_eq!(
                tx.validate_chain_and_nonce(tx.chain_id),
                Err(ProtocolError::SequenceSaturated)
            );
        }
        assert_eq!(classify_nonce(U256::MAX, u64::MAX), Err(ProtocolError::NonceFreeSequence));
        assert_eq!(classify_nonce(U256::MAX, 0), Ok(NonceMode::NonceFree));
    }
}
