//! Test utilities for the `kona-hardforks` crate.

use alloc::vec::Vec;
use alloy_consensus::transaction::Recovered;
use alloy_eips::Encodable2718;
use alloy_primitives::{Address, B256, U256, keccak256};
// [MANTLE] Runs the upgrade deposits on evm2 through op-evm2, the executor of the node and of the
// proof, in place of op-revm.
use evm2::evm::{InMemoryDB, env::BlockEnv};
use op_alloy_consensus::TxDeposit;
use op_evm2::{OpEvmTypes, OpSpecId, OpTx, OpTypedTx, OpVersion, op_evm, op_precompiles};

/// Runs an upgrade deposit transaction that deploys a contract in an in-memory EVM, and checks that
/// the contract deploys to the expected address and with the expected codehash.
pub(crate) fn check_deployment_code(
    deployment_tx: TxDeposit,
    expected_address: Address,
    expected_code_hash: B256,
) {
    let from = deployment_tx.from;
    let encoded = deployment_tx.encoded_2718().into();
    let tx = Recovered::new_unchecked(OpTx::new(OpTypedTx::Deposit(deployment_tx), encoded), from);

    let mut db = InMemoryDB::default();
    let block = BlockEnv::<OpEvmTypes> { gas_limit: U256::from(u64::MAX), ..Default::default() };
    let mut evm = op_evm(OpVersion::new(OpSpecId::LAGOON, 1), block, &mut db, op_precompiles);
    let executed = evm.transact(&tx).expect("Failed to run deployment transaction").detach();
    assert!(executed.result.status, "Failed to deploy contract: {:?}", executed.result);

    let deployed = executed
        .pending_state
        .account_changes()
        .filter(|account| account.created)
        .filter_map(|account| Some((account.address, account.code?.1.original_bytes())))
        .collect::<Vec<_>>();
    let [(address, code)] = deployed.as_slice() else {
        panic!("Expected one deployed contract, got {deployed:?}");
    };
    assert_ne!(*address, Address::ZERO, "Contract deployed to the zero address");
    assert_eq!(*address, expected_address, "Contract deployed to an unexpected address");
    assert_eq!(keccak256(code), expected_code_hash);
}
