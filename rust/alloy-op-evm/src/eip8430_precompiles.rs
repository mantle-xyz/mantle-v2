//! Stateful `MantleEIP8430Upgrade` registrations for the alloy EVM factory.
use alloc::string::ToString;
use alloy_evm::precompiles::{DynPrecompile, PrecompilesMap};
use op_revm::{
    OpSpecId,
    precompiles::{
        OpPrecompiles,
        eip8430::{self, Input, NONCE_MANAGER, Read, TX_CONTEXT},
    },
};
use revm::precompile::{PrecompileError, PrecompileId};

pub(crate) fn for_spec(spec: OpSpecId) -> PrecompilesMap {
    let mut map = PrecompilesMap::from_static(OpPrecompiles::new_with_spec(spec).precompiles());
    if spec.has_native_aa() {
        map.extend_precompiles(
            [(NONCE_MANAGER, "getNonce"), (TX_CONTEXT, "transactionContext")].map(
                |(address, name)| {
                    (
                        address,
                        DynPrecompile::new_stateful(
                            PrecompileId::Custom(name.into()),
                            move |mut call| {
                                let input = Input {
                                    data: call.data,
                                    gas: call.gas,
                                    value: call.value,
                                    direct: call.is_direct_call(),
                                    origin: call.internals.tx_origin(),
                                };
                                eip8430::dispatch(address, input, |read| match read {
                                    Read::Lane(slot) => call
                                        .internals
                                        .sload(NONCE_MANAGER, slot)
                                        .map(|load| (load.data, load.is_cold))
                                        .map_err(|e| PrecompileError::Fatal(e.to_string())),
                                    Read::Identity(slot) => {
                                        Ok((call.internals.tload(TX_CONTEXT, slot), false))
                                    }
                                })
                            },
                        ),
                    )
                },
            ),
        );
    }
    map
}

#[cfg(test)]
mod tests {
    use super::*;
    use alloy_primitives::{Address, Bytes, U256};
    use op_alloy::consensus::transaction::eip8430::nonce_manager;
    use op_revm::{DefaultOp, api::default_ctx::OpContext};
    use revm::{
        Context,
        context_interface::{ContextTr, JournalTr},
        database::InMemoryDB,
        handler::PrecompileProvider,
        interpreter::{
            CallInput, CallInputs, CallScheme, CallValue, InstructionResult, InterpreterResult,
        },
        state::AccountInfo,
    };
    use serde_json::Value;

    fn run_vectors<P>(mut provider: P)
    where
        P: PrecompileProvider<OpContext<InMemoryDB>, Output = InterpreterResult>,
    {
        let v: Value = serde_json::from_str(include_str!(
            "../../op-alloy/testdata/eip8430/precompile-gas-v1.json"
        ))
        .unwrap();
        assert_eq!(v["cases"].as_array().unwrap().len(), 25);
        let addr = |key: &str| v["prestate"][key].as_str().unwrap().parse::<Address>().unwrap();
        let slot: U256 = nonce_manager::nonce_slot(addr("account"), U256::from(7)).into();
        for c in v["cases"].as_array().unwrap() {
            let id = c["id"].as_str().unwrap();
            let address = if c["target"] == "nonceManager" { NONCE_MANAGER } else { TX_CONTEXT };
            let mut db = InMemoryDB::default();
            db.insert_account_info(NONCE_MANAGER, AccountInfo { nonce: 1, ..Default::default() });
            db.insert_account_storage(NONCE_MANAGER, slot, U256::from(7)).unwrap();
            db.insert_account_storage(
                NONCE_MANAGER,
                nonce_manager::nonce_slot(addr("account"), U256::MAX).into(),
                U256::from(9),
            )
            .unwrap();
            let mut ctx = Context::op().with_db(db);
            ctx.tx.base.caller = addr("ordinaryOrigin");
            let gas_limit = c["forwardedGas"].as_u64().unwrap();
            let call = CallInputs {
                gas_limit,
                reservoir: 0,
                caller: Address::repeat_byte(0x99),
                target_address: address,
                bytecode_address: address,
                input: CallInput::Bytes(c["calldata"].as_str().unwrap().parse().unwrap()),
                value: CallValue::Transfer(U256::from(c["value"].as_u64().unwrap())),
                scheme: CallScheme::Call,
                known_bytecode: Default::default(),
                is_static: false,
                return_memory_offset: 0..0,
                charged_new_account_state_gas: false,
            };
            let j = ctx.journal_mut();
            j.load_account(NONCE_MANAGER).unwrap();
            if c["initialSlot"] == "warm" {
                j.sload(NONCE_MANAGER, slot).unwrap();
            }
            if c["transaction"] == "native" {
                j.tstore(
                    TX_CONTEXT,
                    eip8430::SENDER_SLOT,
                    addr("transactionSender").into_word().into(),
                );
                j.tstore(
                    TX_CONTEXT,
                    eip8430::PAYER_SLOT,
                    addr("transactionPayer").into_word().into(),
                );
            }
            let cp = j.checkpoint();
            let result = provider.run(&mut ctx, &call).unwrap().unwrap();
            if result.result.is_ok() {
                ctx.journal_mut().checkpoint_commit();
            } else {
                ctx.journal_mut().checkpoint_revert(cp);
            }
            let expected = &c["expected"];
            assert_eq!(
                result.result,
                match expected["status"].as_str().unwrap() {
                    "return" => InstructionResult::Return,
                    "revert" => InstructionResult::Revert,
                    "outOfGas" => InstructionResult::PrecompileOOG,
                    _ => panic!("{id}"),
                },
                "{id}"
            );
            assert_eq!(
                result.output,
                expected["returnData"].as_str().unwrap().parse::<Bytes>().unwrap(),
                "{id}"
            );
            assert_eq!(
                result.gas.total_gas_spent(),
                expected["frameGasUsed"].as_u64().unwrap(),
                "{id}"
            );
            assert_eq!(
                !ctx.journal_mut().sload(NONCE_MANAGER, slot).unwrap().is_cold,
                expected["slotWarmAfter"].as_bool().unwrap(),
                "{id}"
            );
        }
    }
    #[test]
    fn both_providers_match_frozen_dispatch_vectors() {
        run_vectors(for_spec(OpSpecId::MANTLE_EIP8430_UPGRADE));
        run_vectors(OpPrecompiles::new_with_spec(OpSpecId::MANTLE_EIP8430_UPGRADE));
    }
    #[test]
    fn delegated_native_calls_revert_before_value_and_gas_checks() {
        fn check<P: PrecompileProvider<OpContext<InMemoryDB>, Output = InterpreterResult>>(
            mut provider: P,
        ) {
            let contract = Address::repeat_byte(0x99);
            let mut ctx = Context::op().with_db(InMemoryDB::default());
            for address in [NONCE_MANAGER, TX_CONTEXT] {
                for scheme in [CallScheme::DelegateCall, CallScheme::CallCode] {
                    for value in [U256::ZERO, U256::ONE] {
                        let call = CallInputs {
                            caller: contract,
                            target_address: contract,
                            bytecode_address: address,
                            scheme,
                            value: if scheme == CallScheme::DelegateCall {
                                CallValue::Apparent(value)
                            } else {
                                CallValue::Transfer(value)
                            },
                            input: CallInput::Bytes(Bytes::new()),
                            gas_limit: 100,
                            reservoir: 0,
                            known_bytecode: Default::default(),
                            is_static: false,
                            return_memory_offset: 0..0,
                            charged_new_account_state_gas: false,
                        };
                        let result = provider.run(&mut ctx, &call).unwrap().unwrap();
                        assert_eq!(result.result, InstructionResult::Revert);
                        // keccak256("DelegateCallNotAllowed()")[..4]
                        assert_eq!(result.output.as_ref(), &[0x0d, 0x89, 0x43, 0x8e]);
                        assert_eq!(result.gas.total_gas_spent(), 0);
                    }
                }
            }
        }
        check(for_spec(OpSpecId::MANTLE_EIP8430_UPGRADE));
        check(OpPrecompiles::new_with_spec(OpSpecId::MANTLE_EIP8430_UPGRADE));
    }

    #[test]
    fn native_addresses_are_registered_and_warm_only_on_mantle_eip8430_upgrade() {
        fn check<P: PrecompileProvider<OpContext<InMemoryDB>>>(
            p: &P,
            spec: OpSpecId,
            active: bool,
        ) {
            let mut expected =
                OpPrecompiles::new_with_spec(spec).precompiles().addresses_set().clone();
            if active {
                expected.extend([NONCE_MANAGER, TX_CONTEXT]);
            }
            assert_eq!(p.warm_addresses(), &expected, "{spec:?}");
            for addr in [TX_CONTEXT, NONCE_MANAGER] {
                assert_eq!(p.contains(&addr), active, "{spec:?}");
            }
        }
        let mut provider = OpPrecompiles::default();
        for (spec, active) in [
            (OpSpecId::BEDROCK, false),
            (OpSpecId::REGOLITH, false),
            (OpSpecId::CANYON, false),
            (OpSpecId::ECOTONE, false),
            (OpSpecId::FJORD, false),
            (OpSpecId::GRANITE, false),
            (OpSpecId::HOLOCENE, false),
            (OpSpecId::ISTHMUS, false),
            (OpSpecId::JOVIAN, false),
            (OpSpecId::OSAKA, false),
            (OpSpecId::ARSIA, false),
            (OpSpecId::MANTLE_EIP8430_UPGRADE, true),
            (OpSpecId::KARST, false),
            (OpSpecId::LAGOON, false),
            (OpSpecId::MANTLE_EIP8430_UPGRADE, true),
        ] {
            assert_eq!(spec.has_native_aa(), active, "{spec:?}");
            check(&for_spec(spec), spec, active);
            <OpPrecompiles as PrecompileProvider<OpContext<InMemoryDB>>>::set_spec(
                &mut provider,
                spec,
            );
            check(&provider, spec, active);
        }
    }
}
