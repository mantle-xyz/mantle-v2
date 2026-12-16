//! Contains helpers of the unit tests.
use alloy_hardforks::EthereumHardfork;
use alloy_op_hardforks::{
    EthereumHardforks, ForkCondition, OpChainHardforks, OpHardfork, OpHardforks,
};

/// Returns a chain on which every fork through `genesis` is active from genesis, each
/// `scheduled` fork activates at its timestamp, and every other fork never activates.
pub(crate) fn hardforks(genesis: OpHardfork, scheduled: &[(OpHardfork, u64)]) -> OpChainHardforks {
    OpChainHardforks::new(OpHardfork::VARIANTS.iter().map(|&fork| {
        let condition = if fork == OpHardfork::Bedrock {
            ForkCondition::Block(0)
        } else if fork <= genesis {
            ForkCondition::Timestamp(0)
        } else if let Some(&(_, timestamp)) = scheduled.iter().find(|(f, _)| *f == fork) {
            ForkCondition::Timestamp(timestamp)
        } else {
            ForkCondition::Never
        };
        (fork, condition)
    }))
}

/// `[MANTLE]` A Mantle chain with the OP forks of `op`, on which Arsia activates at `arsia`.
#[derive(Clone, Debug)]
pub(crate) struct MantleChain {
    pub(crate) op: OpChainHardforks,
    pub(crate) arsia: u64,
}

impl EthereumHardforks for MantleChain {
    fn ethereum_fork_activation(&self, fork: EthereumHardfork) -> ForkCondition {
        self.op.ethereum_fork_activation(fork)
    }
}

impl OpHardforks for MantleChain {
    fn op_fork_activation(&self, fork: OpHardfork) -> ForkCondition {
        self.op.op_fork_activation(fork)
    }

    fn is_mantle(&self) -> bool {
        true
    }

    fn is_mantle_arsia_active_at_timestamp(&self, timestamp: u64) -> bool {
        timestamp >= self.arsia
    }
}
