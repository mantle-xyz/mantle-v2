//! Block-level regression cases shared by the executor and downstream integrations.
use super::*;
use alloy_consensus::crypto::secp256k1::sign_message;
use op_alloy::consensus::{
    SignedEip8430, TxEip8430,
    transaction::eip8430::{Call, Payer, ProtocolError, nonce_manager},
};
use op_revm::constants::{
    BASE_FEE_RECIPIENT, GAS_ORACLE_CONTRACT, OPERATOR_FEE_RECIPIENT, TOKEN_RATIO_SLOT,
};

fn p0() -> Value {
    serde_json::from_str(include_str!("../../../../../op-alloy/testdata/eip8430/v1.json")).unwrap()
}

fn row<'a>(rows: &'a Value, id: &str) -> &'a Value {
    rows.as_array().unwrap().iter().find(|v| v["id"] == id).unwrap()
}

// Keys 1 and 2 are the public Alice and Bob fixture keys used by P0.
pub(super) fn sign_body(body: TxEip8430) -> Recovered<OpTxEnvelope> {
    let sender = alloy_primitives::address!("7e5f4552091a69125d5dfcb7b8c2659029395bdf");
    let auth = |key, digest, named| {
        let mut data = Vec::new();
        if named {
            data.extend_from_slice(Address::with_last_byte(1).as_slice());
        }
        data.extend_from_slice(
            &sign_message(B256::with_last_byte(key), digest).unwrap().as_bytes(),
        );
        Bytes::from(data)
    };
    let sender_auth = auth(1, body.sender_signature_hash(), body.sender.is_some());
    let payer_auth = match body.payer {
        Payer::SelfPay => Bytes::new(),
        Payer::Named(_) => auth(2, body.payer_signature_hash(sender), true),
        Payer::Open => auth(2, body.payer_signature_hash(sender), false),
    };
    let signed = SignedEip8430::new(body, sender_auth, payer_auth);
    assert_eq!(signed.authorize().unwrap().sender(), sender);
    Recovered::new_unchecked(OpTxEnvelope::Eip8430(signed), sender)
}

#[test]
fn p0_consensus_errors_and_time_windows_in_blocks() {
    let vectors = p0();
    let expected = [
        ("chain-id-5000", ProtocolError::ChainId),
        ("max-nonzero-sequence", ProtocolError::NonceFreeSequence),
        ("max-no-expiry", ProtocolError::MissingExpiry),
        ("lane-with-delegation", ProtocolError::DelegationNonce),
        ("sequence-saturated", ProtocolError::SequenceSaturated),
    ];
    let negatives = vectors["invalidTransactions"].as_array().unwrap();
    assert_eq!(
        negatives.iter().filter(|r| r["mantleRejectAt"] == "consensus").count(),
        expected.len()
    );
    let mut f = fixture();
    for (id, reason) in expected {
        let v = row(&vectors["invalidTransactions"], id);
        assert_eq!(v["mantleRejectAt"], "consensus");
        let tx = fixture_tx(v);
        let signed = tx.inner().as_eip8430().unwrap();
        signed.authorize().unwrap();
        assert_eq!(signed.body().validate_chain_and_nonce(1337), Err(reason));
        assert_block_rejects(&f, &tx, &reason.to_string());
    }
    let checks = vectors["timeChecks"].as_array().unwrap();
    assert_eq!(checks.len(), 25);
    for check in checks {
        let id = check["transaction"].as_str().unwrap();
        let v = vectors["transactions"]
            .as_array()
            .unwrap()
            .iter()
            .chain(vectors["boundaryTransactions"].as_array().unwrap())
            .find(|v| v["id"] == id)
            .unwrap();
        f["timestamp"] = check["blockTimestampSeconds"].clone();
        let tx = fixture_tx(v);
        if check["consensusTimeValid"].as_bool().unwrap() {
            let mut db = fixture_db(&f);
            let mut block = fixture_executor(&mut db, &f, 1_000_000, false);
            block.apply_pre_execution_changes().unwrap();
            block.execute_transaction(&tx).unwrap();
            assert_eq!(block.receipts.len(), 1);
        } else {
            assert_block_rejects(&f, &tx, "outside the EIP-8430 validity window");
        }
    }
}

fn assert_block_rejects(f: &Value, tx: &Recovered<OpTxEnvelope>, reason: &str) {
    let mut db = fixture_db(f);
    empty_block(&mut db, ActivateAt(0), f["timestamp"].as_u64().unwrap());
    let before = fixture_state_root(&db);
    let mut block = fixture_executor(&mut db, f, 1_000_000, false);
    let err = block.execute_transaction(tx).unwrap_err();
    assert!(matches!(err, BlockExecutionError::Validation(_)), "{err:?}");
    assert!(err.to_string().contains(reason), "{err:?}, expected {reason}");
    assert!(block.receipts.is_empty());
    assert_eq!((block.gas_used, block.evm_gas_used), (0, 0));
    drop(block);
    assert_eq!(fixture_state_root(&db), before);
}

fn install_fee_parameters(db: &mut State<InMemoryDB>) {
    db.insert_account_with_storage(
        L1_BLOCK_CONTRACT,
        AccountInfo::default(),
        [
            (L1_BASE_FEE_SLOT, U256::from(1_000_000)),
            (ECOTONE_L1_FEE_SCALARS_SLOT, U256::from(1) << 96),
            (OPERATOR_FEE_SCALARS_SLOT, (U256::from(1_000_000) << 64) + U256::from(7)),
        ]
        .into_iter()
        .collect(),
    );
    db.insert_account_with_storage(
        GAS_ORACLE_CONTRACT,
        AccountInfo::default(),
        core::iter::once((TOKEN_RATIO_SLOT, U256::ONE)).collect(),
    );
}

#[test]
fn sponsored_token_compensation_commits_only_with_sufficient_tokens() {
    let f = fixture();
    let sender = fixture_tx(&f["transactions"][0]).signer();
    let payer: Address = f["accounts"][1]["address"].as_str().unwrap().parse().unwrap();
    let token = Address::repeat_byte(0x55);
    let marker = Address::repeat_byte(0x66);
    let mut transfer = Vec::from(alloy_primitives::hex!("a9059cbb"));
    transfer.extend_from_slice(payer.into_word().as_slice());
    transfer.extend_from_slice(&U256::from(100).to_be_bytes::<32>());
    let mut body = fixture_tx(&f["transactions"][0]).inner().as_eip8430().unwrap().body().clone();
    body.payer = Payer::named(payer).unwrap();
    body.calls = vec![
        vec![Call { to: token, value: U256::ZERO, data: transfer.into() }],
        vec![Call { to: marker, value: U256::ZERO, data: Bytes::new() }],
    ]
    .try_into()
    .unwrap();
    let tx = sign_body(body);
    let raw = tx.inner().encoded_2718();
    let beneficiary: Address = f["beneficiary"].as_str().unwrap().parse().unwrap();
    for inspect in [false, true] {
        for (initial, success) in [(99u64, false), (100, true)] {
            let mut db = fixture_db(&f);
            db.insert_account(sender, AccountInfo::default());
            let payer_balance = db.basic(payer).unwrap().unwrap().balance;
            // solc 0.8.30 --strict-assembly --optimize --bin compensation-token.yul
            let runtime = alloy_primitives::hex!(
                "63a9059cbb5f3560e01c036038576024353354818110602f57819003335560043590815401905560015f5260205ff35b60015f5360015ffd5b5f80fd"
            );
            let token_info = AccountInfo::default().with_code(Bytecode::new_legacy(runtime.into()));
            let sender_slot: U256 = sender.into_word().into();
            let payer_slot: U256 = payer.into_word().into();
            db.insert_account_with_storage(
                token,
                token_info,
                [(sender_slot, U256::from(initial)), (payer_slot, U256::from(7))]
                    .into_iter()
                    .collect(),
            );
            // SSTORE(0, 1), LOG0(0, 0), STOP.
            db.insert_account(
                marker,
                AccountInfo::default().with_code(Bytecode::new_legacy(
                    alloy_primitives::hex!("60015f555f5fa000").into(),
                )),
            );
            install_fee_parameters(&mut db);
            let spec = OpSpecId::MANTLE_EIP8430_UPGRADE;
            let mut fees = L1BlockInfo::try_fetch(&mut db, U256::ONE, spec).unwrap();
            let l1 = fees.calculate_tx_l1_cost(&raw, spec);
            assert!(l1 > U256::ZERO);
            let mut block = fixture_executor(&mut db, &f, 1_000_000, inspect);
            block.apply_pre_execution_changes().unwrap();
            let output = block.execute_transaction_without_commit(&tx).unwrap();
            let outcome = output.eip8430.unwrap();
            assert_eq!(outcome.payer, payer);
            assert_eq!(outcome.committed_phases, if success { 2 } else { 0 });
            if !success {
                assert_eq!(output.inner.result.result.output().unwrap().as_ref(), &[1]);
            }
            block.commit_transaction(output);
            let receipt = &block.receipts[0];
            let op_alloy::consensus::OpReceiptEnvelope::Eip8430(native) = receipt else {
                panic!("expected native receipt")
            };
            assert_eq!(native.receipt.committed_phases, outcome.committed_phases);
            assert_eq!(receipt.status(), success);
            assert_eq!(receipt.logs().len(), usize::from(success));
            let used = U256::from(receipt.cumulative_gas_used());
            let price = U256::from(tx.inner().effective_gas_price(Some(123)));
            let operator = fees.operator_fee_charge(&raw, used);
            assert!(operator > U256::ZERO);
            drop(block);
            assert_eq!(
                db.storage(token, sender_slot).unwrap(),
                U256::from(if success { 0 } else { initial })
            );
            assert_eq!(
                db.storage(token, payer_slot).unwrap(),
                U256::from(if success { 107 } else { 7 })
            );
            assert_eq!(db.storage(marker, U256::ZERO).unwrap(), U256::from(u64::from(success)));
            let sender_info = db.basic(sender).unwrap().unwrap();
            assert_eq!((sender_info.nonce, sender_info.balance), (1, U256::ZERO));
            let balance = |db: &mut State<InMemoryDB>, addr| {
                db.basic(addr).unwrap().unwrap_or_default().balance
            };
            assert_eq!(payer_balance - balance(&mut db, payer), used * price + l1 + operator);
            assert_eq!(balance(&mut db, BASE_FEE_RECIPIENT), used * U256::from(123));
            assert_eq!(balance(&mut db, beneficiary), used * (price - U256::from(123)));
            assert_eq!(balance(&mut db, L1_FEE_RECIPIENT), l1);
            assert_eq!(balance(&mut db, OPERATOR_FEE_RECIPIENT), operator);
        }
    }
}

#[test]
fn gas_and_nonce_boundaries_survive_block_admission() {
    let f = fixture();
    let vectors = p0();
    for (id, floor) in [("A0", true), ("B7", false)] {
        let tx = fixture_tx(row(&vectors["transactions"], id));
        let mut body = tx.inner().as_eip8430().unwrap().body().clone();
        let gas = body.intrinsic_gas(tx.signer()).unwrap();
        assert_eq!(gas.sender_floor > gas.sender_intrinsic, floor);
        body.gas_limit = gas.sender_intrinsic.max(gas.sender_floor) - 1;
        let reason = body.validate_gas_limit(tx.signer()).unwrap_err();
        assert_block_rejects(&f, &sign_body(body), &reason.to_string());
    }
    let tx = fixture_tx(&f["transactions"][0]);
    let sender = tx.signer();
    let mut body = tx.inner().as_eip8430().unwrap().body().clone();
    let mut db = fixture_db(&f);
    let mut block = fixture_executor(&mut db, &f, 2_000_000, false);
    block.apply_pre_execution_changes().unwrap();
    block.execute_transaction(&tx).unwrap();
    let high = U256::from(1) << 64;
    for key in [U256::from(7), high] {
        body.nonce_key = key;
        block.execute_transaction(&sign_body(body.clone())).unwrap();
    }
    for (seq, reason) in [(0, "nonce 0 too low"), (2, "nonce 2 too high")] {
        body.nonce_sequence = seq;
        let gas = block.gas_used;
        let err = block.execute_transaction(&sign_body(body.clone())).unwrap_err();
        assert!(err.to_string().to_lowercase().contains(reason), "{err}");
        assert_eq!(block.receipts.len(), 3);
        assert_eq!(block.gas_used, gas);
    }
    let legacy = recovered_legacy_from(
        sender,
        TxLegacy {
            chain_id: Some(1337),
            nonce: 1,
            gas_limit: 21_000,
            gas_price: 123,
            to: TxKind::Call(Address::repeat_byte(0x77)),
            ..Default::default()
        },
    );
    block.execute_transaction(&legacy).unwrap();
    body.nonce_key = U256::ZERO;
    body.nonce_sequence = 2;
    block.execute_transaction(&sign_body(body)).unwrap();
    let first = fixture_tx(row(&vectors["transactions"], "BM"));
    block.execute_transaction(&first).unwrap();
    let gas = block.gas_used;
    for v in vectors["relatedTransactions"].as_array().unwrap() {
        let err = block.execute_transaction(&fixture_tx(v)).unwrap_err();
        assert!(err.to_string().contains("unexpired EIP-8430 replay ID"), "{err}");
        assert_eq!(block.gas_used, gas);
        assert_eq!(block.receipts.len(), 6);
    }
    drop(block);
    assert_eq!(db.basic(sender).unwrap().unwrap().nonce, 3);
    for key in [U256::from(7), high] {
        assert_eq!(
            db.storage(NONCE_MANAGER, nonce_manager::nonce_slot(sender, key).into()).unwrap(),
            U256::ONE
        );
    }
}

#[test]
fn historical_envelopes_and_receipts_across_activation() {
    use alloy_consensus::{TxEip1559, TxEip7702};
    use alloy_eips::eip7702::Authorization;
    use op_revm::transaction::bvm_eth::BvmEth;
    let f = fixture();
    let sender = fixture_tx(&f["transactions"][0]).signer();
    let delegator: Address = f["accounts"][1]["address"].as_str().unwrap().parse().unwrap();
    let target = Address::repeat_byte(0x77);
    let auth = Authorization { chain_id: U256::from(1337), address: target, nonce: 0 };
    let sig = sign_message(B256::with_last_byte(2), auth.signature_hash()).unwrap();
    let legacy = TxLegacy {
        chain_id: Some(1337),
        gas_price: 123,
        gas_limit: 21_000,
        to: target.into(),
        ..Default::default()
    };
    let dynamic = TxEip1559 {
        chain_id: 1337,
        nonce: 1,
        max_fee_per_gas: 123,
        gas_limit: 21_000,
        to: target.into(),
        ..Default::default()
    };
    let set_code = TxEip7702 {
        chain_id: 1337,
        nonce: 2,
        max_fee_per_gas: 123,
        gas_limit: 100_000,
        to: target,
        authorization_list: vec![auth.into_signed(sig)],
        ..Default::default()
    };
    let sign = |digest| sign_message(B256::with_last_byte(1), digest).unwrap();
    let deposit = TxDeposit {
        source_hash: B256::repeat_byte(0x33),
        from: sender,
        to: target.into(),
        gas_limit: 60_000,
        eth_value: U256::from(10),
        eth_tx_value: Some(U256::from(4)),
        ..Default::default()
    };
    let payload = PostExecPayload { version: 1, block_number: 1, gas_refund_entries: vec![] };
    let txs = [
        OpTxEnvelope::Legacy(legacy.clone().into_signed(sign(legacy.signature_hash()))),
        OpTxEnvelope::Eip1559(dynamic.clone().into_signed(sign(dynamic.signature_hash()))),
        OpTxEnvelope::Eip7702(set_code.clone().into_signed(sign(set_code.signature_hash()))),
        OpTxEnvelope::Deposit(deposit.seal_slow()),
        OpTxEnvelope::PostExec(build_post_exec_tx(1, vec![]).seal_slow()),
    ];
    let mut previous = None;
    let time = f["timestamp"].as_u64().unwrap();
    for activation in [time + 1, time] {
        let mut db = fixture_db(&f);
        // The BVM_ETH predeploy exists on both sides of activation.
        db.insert_account(BvmEth::ADDRESS, AccountInfo { nonce: 1, ..Default::default() });
        let mut block = fixture_executor_at(&mut db, &f, 1_000_000, false, ActivateAt(activation));
        block.apply_pre_execution_changes().unwrap();
        block.set_post_exec_mode(PostExecMode::Verify(payload.clone()));
        for tx in &txs {
            let sender = tx.recover_signer().unwrap();
            block.execute_transaction(&Recovered::new_unchecked(tx.clone(), sender)).unwrap();
            let receipt = block.receipts.last().unwrap();
            assert_eq!(receipt.ty(), tx.ty());
            assert!(receipt.status());
        }
        let (_, output) = block.finish().unwrap();
        assert_eq!(output.receipts[3].logs().len(), 2);
        assert_eq!(
            db.basic(delegator).unwrap().unwrap().code_hash,
            Bytecode::new_eip7702(target).hash_slow()
        );
        assert_eq!(
            db.storage(BvmEth::ADDRESS, BvmEth::get_balance_slot(sender)).unwrap(),
            U256::from(6)
        );
        assert_eq!(
            db.storage(BvmEth::ADDRESS, BvmEth::get_balance_slot(target)).unwrap(),
            U256::from(4)
        );
        assert_eq!(db.basic(NONCE_MANAGER).unwrap().is_some(), time >= activation);
        let encoded: Vec<_> = output.receipts.iter().map(|r| r.encoded_2718()).collect();
        if let Some(before) = previous.replace(encoded.clone()) {
            assert_eq!(before, encoded);
        }
    }
}

#[derive(Default)]
struct RootCallTrace(Vec<Value>);

impl<DB: revm::Database> revm::Inspector<crate::OpEvmContext<DB>> for RootCallTrace {
    fn call_end(
        &mut self,
        ctx: &mut crate::OpEvmContext<DB>,
        inputs: &CallInputs,
        out: &mut CallOutcome,
    ) {
        use revm::context_interface::JournalTr;
        if ctx.journal().depth() == 1 {
            self.0.push(serde_json::json!({
                "from": inputs.caller.to_string().to_lowercase(),
                "to": inputs.target_address.to_string().to_lowercase(),
                "depth": ctx.journal().depth(),
                "gasUsed": out.result.gas.total_gas_spent(),
                "output": out.result.output.to_string(),
                "success": out.result.is_ok(),
            }));
        }
    }
}

#[test]
fn signed_block_root_call_trace() {
    let f = fixture();
    let mut db = fixture_db(&f);
    let env = fixture_env(&f, 1_000_000, ActivateAt(0));
    let evm = OpEvmFactory::<crate::OpTx>::default().create_evm_with_inspector(
        &mut db,
        env,
        RootCallTrace::default(),
    );
    let mut block = OpBlockExecutor::new(
        evm,
        OpBlockExecutionCtx::default(),
        ActivateAt(0),
        OpAlloyReceiptBuilder::default(),
    );
    block.apply_pre_execution_changes().unwrap();
    for row in f["transactions"].as_array().unwrap() {
        block.execute_transaction(&fixture_tx(row)).unwrap();
        let (_, trace, _) = block.evm_mut().components_mut();
        let frames = core::mem::take(&mut trace.0);
        assert_eq!(serde_json::json!(frames), row["rootCalls"], "{}", row["id"]);
    }
}

#[test]
fn invalid_native_material_is_rejected_before_execution() {
    use crate::{OpTx, tx::Eip8430InputError};
    use op_alloy::consensus::transaction::eip8430::AuthorizationError;
    let f = fixture();
    let tx = fixture_tx(&f["transactions"][1]);
    let mut missing = OpTx::from_recovered_tx(tx.inner(), tx.signer());
    missing.enveloped_tx = None;
    let wrong_raw = OpTx::from_encoded_tx(tx.inner(), tx.signer(), Bytes::new());
    let signed = tx.inner().as_eip8430().unwrap();
    let mut body = signed.body().clone();
    body.gas_limit = u64::MAX;
    let overflow = sign_body(body);
    let invalid =
        SignedEip8430::new(signed.body().clone(), signed.sender_auth().clone(), Bytes::new());
    let cases = [
        (missing, Eip8430InputError::MissingSignedInput),
        (wrong_raw, Eip8430InputError::RawMismatch),
        (
            OpTx::from_recovered_tx(overflow.inner(), tx.signer()),
            Eip8430InputError::Protocol(ProtocolError::Overflow),
        ),
        (
            OpTx::from_recovered_tx(&OpTxEnvelope::Eip8430(invalid), tx.signer()),
            Eip8430InputError::Authorization(AuthorizationError::Format),
        ),
    ];
    for inspect in [false, true] {
        let mut db = fixture_db(&f);
        empty_block(&mut db, ActivateAt(0), f["timestamp"].as_u64().unwrap());
        let before = fixture_state_root(&db);
        let mut block = fixture_executor(&mut db, &f, 1_000_000, inspect);
        for (material, reason) in &cases {
            let err = block.evm_mut().transact_raw(material.clone()).unwrap_err();
            let revm::context::result::EVMError::Transaction(err) = err else {
                panic!("expected transaction error, got {err:?}");
            };
            assert_eq!(err.0, op_revm::OpTransactionError::InvalidEip8430Input(reason.to_string()));
        }
        drop(block);
        assert_eq!(fixture_state_root(&db), before);
    }
}

#[cfg(feature = "rpc")]
#[test]
fn simulation_requests_resolve_and_charge_the_fixture_payer() {
    use crate::tx::{Eip8430InputError, simulation_eip8430_tx_env};
    use op_alloy::{consensus::OpTypedTransaction, rpc_types::OpTransactionRequest};
    use op_revm::Eip8430ExecutionMode;
    let f = fixture();
    let cases: Value =
        serde_json::from_str(include_str!("../../../../testdata/eip8430/simulation-v1.json"))
            .unwrap();
    for row in cases["cases"].as_array().unwrap() {
        let req: OpTransactionRequest = serde_json::from_value(row["request"].clone()).unwrap();
        let (sender_auth, payer_auth) = req.eip8430_authentication();
        let OpTypedTransaction::Eip8430(body) = req.clone().build_typed_tx().unwrap() else {
            panic!("expected native body")
        };
        let tx =
            simulation_eip8430_tx_env(body, req.as_ref().from, sender_auth, payer_auth).unwrap();
        assert_eq!(
            tx.validate_eip8430_input(Eip8430ExecutionMode::Consensus),
            Err(Eip8430InputError::SimulationOnly)
        );
        let (sender, payer) =
            tx.validate_eip8430_input(Eip8430ExecutionMode::RpcSimulation).unwrap();
        assert_eq!(sender, serde_json::from_value::<Address>(row["sender"].clone()).unwrap());
        assert_eq!(
            payer.address(),
            serde_json::from_value::<Address>(row["payer"].clone()).unwrap()
        );
        let mut plain = None;
        for inspect in [false, true] {
            let mut db = fixture_db(&f);
            empty_block(&mut db, ActivateAt(0), f["timestamp"].as_u64().unwrap());
            let before = db.basic(payer.address()).unwrap().unwrap_or_default().balance;
            let env = fixture_env(&f, 1_000_000, ActivateAt(0));
            let factory = OpEvmFactory::<crate::OpTx>::default().for_rpc_simulation();
            let mut evm = if inspect {
                factory.create_evm_with_inspector(&mut db, env, NoOpInspector {})
            } else {
                factory.create_evm(&mut db, env)
            };
            let result = evm.transact_raw(tx.clone()).unwrap();
            let after = result.state.get(&payer.address()).map_or(before, |a| a.info.balance);
            assert_eq!(after < before, row["chargePayer"].as_bool().unwrap(), "{}", row["id"]);
            if let Some(prev) = plain.replace(result.clone()) {
                assert_eq!(prev, result, "{}", row["id"]);
            }
        }
    }
}

// Pair the request's execution material with a placeholder for the simulated block body.
fn simulation_candidate(row: &Value) -> (crate::OpTx, Recovered<OpTxEnvelope>) {
    let original = fixture_tx(row);
    let sender = original.signer();
    let body = original.inner().as_eip8430().unwrap().body();
    let env = crate::tx::simulation_eip8430_tx_env(body.clone(), Some(sender), None, None).unwrap();
    let placeholder = SignedEip8430::new(body.clone(), Bytes::new(), Bytes::new());
    (env, Recovered::new_unchecked(placeholder.into(), sender))
}

#[test]
fn simulate_v1_omits_only_the_l1_data_fee_for_unsigned_native_candidates() {
    use op_revm::Eip8430ExecutionMode::{Consensus, RpcSimulateV1, RpcSimulation};

    let f = fixture();
    let mut body = fixture_tx(&f["transactions"][0]).inner().as_eip8430().unwrap().body().clone();
    let payer: Address = f["accounts"][1]["address"].as_str().unwrap().parse().unwrap();
    body.payer = Payer::named(payer).unwrap();
    let signed = sign_body(body.clone());
    let simulated =
        crate::tx::simulation_eip8430_tx_env(body.clone(), Some(signed.signer()), None, None)
            .unwrap();
    let placeholder = Recovered::new_unchecked(
        SignedEip8430::new(body.clone(), Bytes::new(), Bytes::new()).into(),
        signed.signer(),
    );
    let spec = OpSpecId::MANTLE_EIP8430_UPGRADE;
    for (mode, use_signed) in
        [(RpcSimulateV1, false), (RpcSimulation, false), (Consensus, true), (RpcSimulateV1, true)]
    {
        let mut db = fixture_db(&f);
        install_fee_parameters(&mut db);
        let mut fees = L1BlockInfo::try_fetch(&mut db, U256::ONE, spec).unwrap();
        let (tx_env, candidate) = if use_signed {
            (crate::OpTx::from_recovered_tx(signed.inner(), signed.signer()), &signed)
        } else {
            (simulated.clone(), &placeholder)
        };
        let encoded = tx_env.enveloped_tx.as_ref().unwrap();
        assert_eq!(encoded.first(), Some(&EIP8430_TX_TYPE_ID));
        let full_l1 = fees.calculate_tx_l1_cost(encoded, spec);
        assert!(full_l1 > U256::ZERO);
        assert!(fees.calculate_tx_l1_cost_for_estimate(encoded, spec, 0) > U256::ZERO);
        let l1 = if mode == RpcSimulateV1 && !use_signed { U256::ZERO } else { full_l1 };
        let operator_limit =
            fees.operator_fee_charge(encoded, U256::from(body.effective_gas_limit().unwrap()));
        // An admission check that still includes L1 would reject this exact balance.
        let balance = body.max_payer_cost(l1, operator_limit).unwrap();
        db.insert_account(payer, AccountInfo { balance, ..Default::default() });
        let factory = OpEvmFactory::<crate::OpTx>::default();
        let factory = match mode {
            RpcSimulateV1 => factory.for_simulate_v1(),
            RpcSimulation => factory.for_rpc_simulation(),
            Consensus => factory,
        };
        let env = fixture_env(&f, 1_000_000, ActivateAt(0));
        let evm = factory.create_evm(&mut db, env);
        let mut block = OpBlockExecutor::new(
            evm,
            OpBlockExecutionCtx::default(),
            ActivateAt(0),
            OpAlloyReceiptBuilder::default(),
        );
        block.apply_pre_execution_changes().unwrap();
        let gas = block.execute_transaction((tx_env, candidate)).unwrap();
        let used = U256::from(gas.tx_gas_used());
        assert!(used > U256::ZERO);
        drop(block);
        let operator = fees.operator_fee_charge(&[EIP8430_TX_TYPE_ID], used);
        assert!(operator > U256::ZERO);
        let price = U256::from(signed.inner().effective_gas_price(Some(123)));
        let mut after = |address| db.basic(address).unwrap().unwrap_or_default().balance;
        assert_eq!(after(L1_FEE_RECIPIENT), l1);
        assert_eq!(balance - after(payer), used * price + operator + l1);
        assert_eq!(after(BASE_FEE_RECIPIENT), used * U256::from(123));
        assert_eq!(after(OPERATOR_FEE_RECIPIENT), operator);
    }
}

#[test]
fn simulate_v1_ordinary_candidate_with_calldata_uses_the_empty_envelope_fee() {
    let f = fixture();
    let sender = fixture_tx(&f["transactions"][0]).signer();
    let tx = recovered_legacy_from(
        sender,
        TxLegacy {
            chain_id: Some(1337),
            gas_price: 123,
            gas_limit: 100_000,
            to: TxKind::Call(Address::repeat_byte(0x55)),
            input: Bytes::from_static(&[1, 2, 3, 4]),
            ..Default::default()
        },
    );
    let mut db = fixture_db(&f);
    install_fee_parameters(&mut db);
    let spec = OpSpecId::MANTLE_EIP8430_UPGRADE;
    let mut fees = L1BlockInfo::try_fetch(&mut db, U256::ONE, spec).unwrap();
    assert!(fees.calculate_tx_l1_cost(&tx.inner().encoded_2718(), spec) > U256::ZERO);
    let evm = OpEvmFactory::<crate::OpTx>::default()
        .for_simulate_v1()
        .create_evm(&mut db, fixture_env(&f, 1_000_000, ActivateAt(0)));
    let mut block = OpBlockExecutor::new(
        evm,
        OpBlockExecutionCtx::default(),
        ActivateAt(0),
        OpAlloyReceiptBuilder::default(),
    );
    block.apply_pre_execution_changes().unwrap();
    let gas = block.execute_transaction(&WithEncoded::new(Bytes::new(), tx)).unwrap();
    assert!(gas.tx_gas_used() > 21_000);
    drop(block);
    assert_eq!(db.basic(L1_FEE_RECIPIENT).unwrap().unwrap_or_default().balance, U256::ZERO);
}

#[test]
fn simulated_block_commits_only_successful_phases_across_candidates() {
    let f = fixture();
    let mut db = fixture_db(&f);
    let factory = OpBlockExecutorFactory::new(
        OpAlloyReceiptBuilder::default(),
        ActivateAt(0),
        PostExecEvmFactoryAdapter::new(OpEvmFactory::<crate::OpTx>::default().for_simulate_v1()),
    );
    let evm = factory.evm_factory().create_evm(&mut db, fixture_env(&f, 1_000_000, ActivateAt(0)));
    let mut block = factory.create_executor(evm, OpBlockExecutionCtx::default());
    block.apply_pre_execution_changes().unwrap();
    let contract = Address::repeat_byte(0x44);
    let mut cumulative_gas = 0;
    for row in &f["transactions"].as_array().unwrap()[1..] {
        let (env, candidate) = simulation_candidate(row);
        let gas = block
            .execute_transaction_with_result_closure((env, &candidate), |result| {
                let outcome = result.eip8430.as_ref().unwrap();
                assert_eq!(outcome.transaction_hash, None);
                assert_eq!(outcome.committed_phases, row["committedPhases"].as_u64().unwrap());
                assert_eq!(
                    result.inner.result.result.logs().len() as u64,
                    row["logs"].as_u64().unwrap()
                );
                assert_eq!(
                    result.inner.result.result.is_success(),
                    row["status"].as_bool().unwrap()
                );
            })
            .unwrap();
        cumulative_gas += gas.tx_gas_used();
        let receipt = block.receipts().last().unwrap();
        assert_eq!(receipt.cumulative_gas_used(), cumulative_gas);
        assert_eq!(receipt.logs().len() as u64, row["logs"].as_u64().unwrap());
        assert!(receipt.logs().iter().all(|log| log.address == contract));
        // Each transaction increments the same slot. B7's second phase reverts and DM
        // can complete both its phases only if it sees B7's previously committed store.
        assert_eq!(
            block.evm.db_mut().storage(contract, U256::ZERO).unwrap(),
            U256::from(block.receipts.len())
        );
    }
}

#[test]
fn simulated_block_checks_candidate_identity_gas_and_execution_origin() {
    let f = fixture();
    let (tx_env, candidate) = simulation_candidate(&f["transactions"][1]);
    let (_, other_body) = simulation_candidate(&f["transactions"][0]);
    let ordinary = recovered_legacy(TxLegacy::default());
    let other_sender = Recovered::new_unchecked(candidate.inner().clone(), Address::ZERO);
    let wire_limit = candidate.inner().gas_limit();
    assert_eq!(tx_env.base.gas_limit, wire_limit + 5_100);
    for (simulation, limit, supplied, message) in [
        (false, 1_000_000, &candidate, "requires RPC simulation"),
        (true, 1_000_000, &other_body, "does not match its candidate"),
        (true, 1_000_000, &other_sender, "does not match its candidate"),
        (true, 1_000_000, &ordinary, "does not match its candidate"),
        (true, wire_limit, &candidate, "gas limit"),
    ] {
        let mut db = fixture_db(&f);
        let factory = OpEvmFactory::<crate::OpTx>::default();
        let factory = if simulation { factory.for_simulate_v1() } else { factory };
        let evm = factory.create_evm(&mut db, fixture_env(&f, limit, ActivateAt(0)));
        let mut block = OpBlockExecutor::new(
            evm,
            OpBlockExecutionCtx::default(),
            ActivateAt(0),
            OpAlloyReceiptBuilder::default(),
        );
        block.apply_pre_execution_changes().unwrap();
        let before = fixture_state_root(block.evm.db());
        let err = block.execute_transaction((tx_env.clone(), supplied)).unwrap_err();
        assert!(err.to_string().contains(message), "{err}");
        assert!(block.receipts.is_empty());
        assert_eq!(block.gas_used, 0);
        assert_eq!(fixture_state_root(block.evm.db()), before);
    }
}

#[test]
fn signed_block_metadata_stays_bound_to_the_envelope_in_simulation_mode() {
    let f = fixture();
    let tx = fixture_tx(&f["transactions"][1]);
    let (env, placeholder) = simulation_candidate(&f["transactions"][1]);
    let mut db = fixture_db(&f);
    let factory = OpEvmFactory::<crate::OpTx>::default().for_simulate_v1();
    let evm = factory.create_evm(&mut db, fixture_env(&f, 1_000_000, ActivateAt(0)));
    let mut block = OpBlockExecutor::new(
        evm,
        OpBlockExecutionCtx::default(),
        ActivateAt(0),
        OpAlloyReceiptBuilder::default(),
    );
    block.apply_pre_execution_changes().unwrap();
    // Equal bodies and signers, different authentication. Signed inputs still require the
    // exact hash even on the same executor that can accept an unsigned request.
    let signed_env = crate::OpTx::from_recovered_tx(tx.inner(), tx.signer());
    let err = block.execute_transaction((signed_env, &placeholder)).unwrap_err();
    assert!(err.to_string().contains("belongs to a different transaction"), "{err}");
    assert!(block.receipts.is_empty());
    block.execute_transaction((env, &placeholder)).unwrap();
    assert_eq!(block.receipts.len(), 1);
}
