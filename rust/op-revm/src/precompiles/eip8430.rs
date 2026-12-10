//! `MantleEIP8430Upgrade` stateful precompiles, shared by node and proof EVM providers.
use alloy_sol_types::{SolCall, SolError, sol};
use op_alloy_consensus::transaction::eip8430::nonce_manager;
use revm::{
    precompile::{PrecompileHalt, PrecompileOutput},
    primitives::{Address, Bytes, U256, address},
};

/// Persistent account and execution address of the Nonce Manager.
pub use nonce_manager::ADDRESS as NONCE_MANAGER;
/// Transaction identity precompile and transient storage owner.
pub const TX_CONTEXT: Address = address!("813000000000000000000000000000000000aa02");
/// Sender identity transient slot.
pub const SENDER_SLOT: U256 = U256::ZERO;
/// Payer identity transient slot.
pub const PAYER_SLOT: U256 = U256::ONE;

sol! {
    function getNonce(address account, uint256 key) external view returns (uint64);
    function getTransactionSender() external view returns (address);
    function getTransactionPayer() external view returns (address);
    error NonPayable();
    error ProtocolNonceNotSupported();
    error DelegateCallNotAllowed();
}

/// Journal read requested by a native getter.
#[derive(Debug)]
pub enum Read {
    /// Persistent nonce slot. Return its full word and its cold flag.
    Lane(U256),
    /// Transient identity slot. No access gas applies.
    Identity(U256),
}

/// Context shared by both native dispatchers.
#[derive(Debug)]
pub struct Input<'a> {
    /// Calldata including selector and any trailing bytes.
    pub data: &'a [u8],
    /// Forwarded regular gas.
    pub gas: u64,
    /// Value visible to this CALL.
    pub value: U256,
    /// True when the target address equals the bytecode address.
    pub direct: bool,
    /// Transaction origin used if an identity slot is zero.
    pub origin: Address,
}

/// Dispatch a registered native address using the current transaction journal.
/// `MantleEIP8430Upgrade` uses the Osaka gas model with a zero state gas reservoir.
pub fn dispatch<E>(
    address: Address,
    input: Input<'_>,
    mut read: impl FnMut(Read) -> Result<(U256, bool), E>,
) -> Result<PrecompileOutput, E> {
    let revert = |gas, selector: [u8; 4]| {
        PrecompileOutput::revert(gas, Bytes::copy_from_slice(&selector), 0)
    };
    let oog = || PrecompileOutput::halt(PrecompileHalt::OutOfGas, 0);
    if !input.direct {
        return Ok(revert(0, DelegateCallNotAllowed::SELECTOR));
    }
    if !input.value.is_zero() {
        return Ok(revert(0, NonPayable::SELECTOR));
    }
    let selector = input.data.get(..4).and_then(|s| s.try_into().ok()).unwrap_or([0; 4]);
    if address == TX_CONTEXT {
        let slot = match selector {
            getTransactionSenderCall::SELECTOR => SENDER_SLOT,
            getTransactionPayerCall::SELECTOR => PAYER_SLOT,
            other => return Ok(revert(0, other)),
        };
        let (identity, _) = read(Read::Identity(slot))?;
        let actor =
            if identity.is_zero() { input.origin } else { Address::from_word(identity.into()) };
        return Ok(if input.gas < 3 {
            oog()
        } else {
            PrecompileOutput::new(3, Bytes::copy_from_slice(actor.into_word().as_slice()), 0)
        });
    }
    debug_assert_eq!(address, NONCE_MANAGER);
    let input_cost = (input.data.len() as u64).div_ceil(32) * 6;
    if input_cost > input.gas {
        return Ok(oog());
    }
    let Ok(call) = getNonceCall::abi_decode_validate(input.data) else {
        return Ok(revert(input_cost, selector));
    };
    match call.key {
        U256::ZERO => Ok(revert(input_cost, ProtocolNonceNotSupported::SELECTOR)),
        U256::MAX => Ok(PrecompileOutput::new(input_cost, Bytes::from_static(&[0; 32]), 0)),
        key => {
            let (word, cold) =
                read(Read::Lane(nonce_manager::nonce_slot(call.account, key).into()))?;
            let gas = input_cost + if cold { 2_100 } else { 100 };
            if gas > input.gas {
                return Ok(oog());
            }
            // The Solidity return type is uint64.
            let sequence = U256::from(word.as_limbs()[0]);
            Ok(PrecompileOutput::new(gas, Bytes::copy_from_slice(&sequence.to_be_bytes::<32>()), 0))
        }
    }
}

pub(super) fn run<CTX: revm::context_interface::ContextTr>(
    context: &mut CTX,
    inputs: &revm::interpreter::CallInputs,
) -> Result<revm::interpreter::InterpreterResult, std::string::String> {
    use revm::context_interface::{JournalTr, Transaction};
    use std::string::ToString;
    let (_, tx, _, journal, _, local) = context.all_mut();
    let data = inputs.input.as_bytes_local(local);
    let input = Input {
        data: data.as_ref(),
        gas: inputs.gas_limit,
        value: inputs.call_value(),
        direct: inputs.bytecode_address == inputs.target_address,
        origin: tx.caller(),
    };
    let output = dispatch(inputs.bytecode_address, input, |read| match read {
        Read::Lane(slot) => {
            journal.load_account(NONCE_MANAGER).map_err(|e| e.to_string())?;
            journal
                .sload(NONCE_MANAGER, slot)
                .map(|v| (v.data, v.is_cold))
                .map_err(|e| e.to_string())
        }
        Read::Identity(slot) => Ok((journal.tload(TX_CONTEXT, slot), false)),
    })?;
    Ok(revm::handler::precompile_output_to_interpreter_result(output, inputs.gas_limit))
}
