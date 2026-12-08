//! Measure independent call frames with the pinned Base precompile dispatchers.
use alloy_evm::{EvmInternals, eth::EthEvmContext, precompiles::PrecompileInput};
use alloy_primitives::{Address, Bytes, U256};
use alloy_sol_types::{SolCall, sol};
use base_common_precompiles::{NonceManagerStorage, TxContextStorage};
use base_precompile_storage::{
    EvmPrecompileStorageProvider, PrecompileHalt, PrecompileStatus, StorageCtx, StorageFeatures,
};
use revm::{context_interface::cfg::GasParams, database::InMemoryDB, primitives::hardfork::SpecId};
use serde_json::{Value, json};

sol! {
    function getNonce(address account, uint256 key) external view returns (uint64);
    function getTransactionSender() external view returns (address);
    function getTransactionPayer() external view returns (address);
}

const SENDER: Address = Address::repeat_byte(0x11);
const PAYER: Address = Address::repeat_byte(0x22);
const ORIGIN: Address = Address::repeat_byte(0x33);
const LANE: u64 = 7;
const SEQUENCE: u64 = 7;
const MAX_SLOT_VALUE: u64 = 9;

#[derive(Clone, Copy)]
enum Target {
    Nonce { slot: Option<(U256, bool)> },
    Context { ordinary: bool },
}

fn measure(id: &str, target: Target, data: &[u8], value: u64, budget: u64) -> Value {
    let mut db = InMemoryDB::default();
    let mut observed_slot = None;
    let mut initial_slot = "none";
    let address = match target {
        Target::Nonce { slot } => {
            if let Some((key, warm)) = slot {
                let location = NonceManagerStorage::nonce_slot(SENDER, key).unwrap();
                let stored = if key == U256::MAX { MAX_SLOT_VALUE } else { SEQUENCE };
                db.insert_account_storage(
                    NonceManagerStorage::ADDRESS,
                    location,
                    U256::from(stored),
                )
                .unwrap();
                observed_slot = Some(location);
                initial_slot = if warm { "warm" } else { "cold" };
            }
            NonceManagerStorage::ADDRESS
        }
        Target::Context { .. } => TxContextStorage::ADDRESS,
    };

    let mut ctx = EthEvmContext::new(db, SpecId::OSAKA);
    ctx.tx.caller =
        if matches!(target, Target::Context { ordinary: true }) { ORIGIN } else { SENDER };
    let mut journal = EvmInternals::from_context(&mut ctx);
    journal.load_account(address).unwrap();
    if let (Some(slot), "warm") = (observed_slot, initial_slot) {
        journal.sload(address, slot).unwrap();
    }
    if matches!(target, Target::Context { ordinary: false }) {
        for (slot, identity) in [(0, SENDER), (1, PAYER)] {
            journal.tstore(address, U256::from(slot), U256::from_be_slice(identity.as_slice()));
        }
    }
    let input = PrecompileInput {
        data,
        gas: budget,
        reservoir: 0,
        caller: SENDER,
        value: U256::from(value),
        target_address: address,
        bytecode_address: address,
        is_static: false,
        internals: journal,
    };
    let result = {
        let mut provider = EvmPrecompileStorageProvider::new_with_storage_features(
            input,
            GasParams::default(),
            StorageFeatures::Cobalt,
        );
        StorageCtx::enter(&mut provider, |scope| match target {
            Target::Nonce { .. } => NonceManagerStorage::new(scope).dispatch(scope, data),
            Target::Context { .. } => TxContextStorage::new(scope).dispatch(scope, data),
        })
        .unwrap()
    };
    let (status, used) = match result.status {
        PrecompileStatus::Success => ("return", result.gas_used),
        PrecompileStatus::Revert => ("revert", result.gas_used),
        PrecompileStatus::Halt(PrecompileHalt::OutOfGas) => ("outOfGas", budget),
    };
    let warm_after = observed_slot.is_some_and(|slot| {
        !EvmInternals::from_context(&mut ctx).sload(address, slot).unwrap().is_cold
    });
    let observed = json!({
        "status": status, "frameGasUsed": used,
        "returnData": result.bytes, "slotWarmAfter": warm_after,
    });
    let mut row = json!({
        "id": id, "calldata": Bytes::copy_from_slice(data), "value": value,
        "forwardedGas": budget, "initialSlot": initial_slot,
        "expected": observed, "expectedSource": "base-dispatch",
    });
    match target {
        Target::Nonce { slot } => {
            row["target"] = json!("nonceManager");
            if slot.is_some_and(|(key, _)| key == U256::MAX) {
                row["baseObservation"] = observed;
                row["expectedSource"] = json!("mantle-td-3.6");
                row["expected"] = json!({
                    "status": "return", "frameGasUsed": 18,
                    "returnData": Bytes::from(getNonceCall::abi_encode_returns(&0)),
                    "slotWarmAfter": false,
                });
            }
        }
        Target::Context { ordinary } => {
            row["target"] = json!("transactionContext");
            row["transaction"] = json!(if ordinary { "ordinary" } else { "native" });
        }
    }
    row
}

pub(super) fn vectors() -> Value {
    let key = U256::from(LANE);
    let cold = Target::Nonce { slot: Some((key, false)) };
    let warm = Target::Nonce { slot: Some((key, true)) };
    let no_slot = Target::Nonce { slot: None };
    let max_slot = Target::Nonce { slot: Some((U256::MAX, false)) };
    let native = Target::Context { ordinary: false };
    let ordinary = Target::Context { ordinary: true };
    let nonce = |key| getNonceCall { account: SENDER, key }.abi_encode();
    let lane = nonce(key);
    let sender = getTransactionSenderCall {}.abi_encode();
    let payer = getTransactionPayerCall {}.abi_encode();
    let mut bad_address = lane.clone();
    bad_address[4] = 1;
    let long_lane = [lane.as_slice(), &[0xff; 32]].concat();
    let unknown = [0xde, 0xad, 0xbe, 0xef];
    let short = [0x12, 0x34];

    let cases = vec![
        measure("ordinary-cold-exact", cold, &lane, 0, 2118),
        measure("ordinary-warm-exact", warm, &lane, 0, 118),
        measure("ordinary-cold-short-one", cold, &lane, 0, 2117),
        measure("ordinary-warm-short-one", warm, &lane, 0, 117),
        measure("input-short-one", cold, &lane, 0, 17),
        measure("protocol-key", no_slot, &nonce(U256::ZERO), 0, 18),
        measure("max-constant", max_slot, &nonce(U256::MAX), 0, 18),
        measure("value-before-input-charge", cold, &lane, 1, 2300),
        measure("unknown-selector", no_slot, &unknown, 0, 6),
        measure("short-selector", no_slot, &short, 0, 6),
        measure("known-selector-truncated", no_slot, &getNonceCall::SELECTOR, 0, 6),
        measure("empty-input", no_slot, &[], 0, 0),
        measure("context-sender", native, &sender, 0, 3),
        measure("context-payer", native, &payer, 0, 3),
        measure("context-value-before-selector", native, &unknown, 1, 2300),
        measure("context-unknown-selector", native, &unknown, 0, 0),
        measure("context-short-selector", native, &short, 0, 0),
        measure("context-output-short-one", native, &payer, 0, 2),
        measure("ordinary-context-sender", ordinary, &sender, 0, 3),
        measure("ordinary-context-payer", ordinary, &payer, 0, 3),
        measure("context-sender-trailing-1", native, &[sender.as_slice(), &[0xa5]].concat(), 0, 3),
        measure(
            "context-payer-trailing-32",
            native,
            &[payer.as_slice(), &[0xff; 32]].concat(),
            0,
            3,
        ),
        measure("nonce-trailing-32-cold", cold, &long_lane, 0, 2124),
        measure("nonce-trailing-32-warm", warm, &long_lane, 0, 124),
        measure("known-selector-invalid-address", cold, &bad_address, 0, 2118),
    ];
    json!({
        "version": 1, "baseCommit": super::BASE_REV,
        "addresses": {
            "nonceManager": NonceManagerStorage::ADDRESS,
            "transactionContext": TxContextStorage::ADDRESS,
        },
        "prestate": {
            "account": SENDER, "laneKey": LANE, "laneSequence": SEQUENCE, "maxKeySlotValue": MAX_SLOT_VALUE,
            "transactionSender": SENDER, "transactionPayer": PAYER, "ordinaryOrigin": ORIGIN,
        },
        "cases": cases,
    })
}
