//! End-to-end call tree checks against the signed block and the real trace builders.
use super::*;
use crate::OpTx;
use op_alloy::consensus::transaction::eip8430::Call;
use revm::{DatabaseCommit, context_interface::result::ResultAndState};
use revm_inspectors::tracing::{TracingInspector, TracingInspectorConfig};

fn trace_transaction<H, E>(
    tx: OpTx,
    mut inspector: TracingInspector,
    execute: impl FnOnce(OpTx, &mut TracingInspector) -> Result<ResultAndState<H>, E>,
) -> Result<(ResultAndState<H>, TracingInspector), E> {
    let result = execute(tx, &mut inspector)?;
    Ok((result, inspector))
}

fn call_inspector() -> TracingInspector {
    TracingInspector::new(TracingInspectorConfig::from_geth_call_config(&Default::default()))
}

#[test]
fn sponsored_halt_uses_the_full_effective_limit_in_both_call_traces() {
    let f = fixture();
    let mut body = fixture_tx(&f["transactions"][1]).inner().as_eip8430().unwrap().body().clone();
    let target = Address::repeat_byte(0x55);
    body.gas_limit = 100_000;
    body.calls =
        vec![vec![Call { to: target, value: U256::ZERO, data: Bytes::new() }]].try_into().unwrap();
    let signed = acceptance::sign_body(body);
    let mut db = fixture_db(&f);
    // INVALID consumes all gas forwarded to the only call.
    db.insert_account(
        target,
        AccountInfo::default().with_code(Bytecode::new_legacy(Bytes::from_static(&[0xfe]))),
    );
    let tx = OpTx::from_recovered_tx(signed.inner(), signed.signer());
    let env = fixture_env(&f, 1_000_000, ActivateAt(0));
    let (result, tracer) = trace_transaction(tx, call_inspector(), |tx, tracer| {
        OpEvmFactory::<OpTx>::default()
            .create_evm_with_inspector(&mut db, env, tracer)
            .transact_raw(tx)
    })
    .unwrap();
    let used = result.result.tx_gas_used();
    assert!(!result.result.is_success());
    assert_eq!(used, 105_100);
    let geth = tracer.geth_builder().geth_call_traces(Default::default(), used);
    let parity = tracer.into_parity_builder().into_transaction_traces();
    let root = &parity[0];
    assert_eq!(geth.calls.len(), 1);
    assert_eq!(geth.gas_used, U256::from(used));
    assert_eq!(root.result.as_ref().unwrap().as_call().unwrap().gas_used, used);
    assert_eq!((geth.gas, root.action.as_call().unwrap().gas), (U256::from(used), used));
}

#[test]
fn call_tree_matches_signed_block_receipts_and_state() {
    let f = fixture();
    let env = fixture_env(&f, 1_000_000, ActivateAt(0));
    let factory = OpEvmFactory::<OpTx>::default();
    let mut db = fixture_db(&f);
    let mut reference = fixture_db(&f);
    empty_block(&mut db, ActivateAt(0), f["timestamp"].as_u64().unwrap());
    let mut block = fixture_executor(&mut reference, &f, 1_000_000, false);
    block.apply_pre_execution_changes().unwrap();
    let mut previous = 0;
    for row in f["transactions"].as_array().unwrap() {
        let signed = fixture_tx(row);
        let env_tx = OpTx::from_recovered_tx(signed.inner(), signed.signer());
        let (actual, tracer) = trace_transaction(env_tx, call_inspector(), |tx, tracer| {
            factory.create_evm_with_inspector(&mut db, env.clone(), tracer).transact_raw(tx)
        })
        .unwrap();
        db.commit(actual.state);
        block.execute_transaction(&signed).unwrap();
        let receipt = block.receipts.last().unwrap();
        assert_eq!(
            Bytes::from(receipt.encoded_2718()),
            row["receipt"].as_str().unwrap().parse::<Bytes>().unwrap()
        );
        let used = receipt.cumulative_gas_used() - previous;
        previous = receipt.cumulative_gas_used();
        assert_eq!(tracer.traces().nodes()[0].trace.gas_used, used);
        let frame = tracer.geth_builder().geth_call_traces(Default::default(), used);
        assert_eq!(frame.from, signed.signer());
        assert_eq!(frame.to, Some(signed.signer()));
        assert!(frame.input.is_empty());
        let body = signed.inner().as_eip8430().unwrap().body();
        assert_eq!(frame.gas, U256::from(body.effective_gas_limit().unwrap()));
        assert_eq!(frame.gas_used, U256::from(used));
        assert_eq!(frame.error.is_none(), receipt.status());
        let calls = row["rootCalls"].as_array().unwrap();
        assert_eq!(frame.calls.len(), calls.len());
        for (frame, expected) in frame.calls.iter().zip(calls) {
            assert_eq!(frame.error.is_none(), expected["success"].as_bool().unwrap());
            assert_eq!(frame.gas_used, U256::from(expected["gasUsed"].as_u64().unwrap()));
            assert_eq!(frame.to, Some(expected["to"].as_str().unwrap().parse().unwrap()));
        }
        let paths = tracer
            .into_parity_builder()
            .into_transaction_traces()
            .into_iter()
            .map(|t| t.trace_address)
            .collect::<Vec<_>>();
        let expected =
            core::iter::once(vec![]).chain((0..calls.len()).map(|i| vec![i])).collect::<Vec<_>>();
        assert_eq!(paths, expected);
    }
    block.finish().unwrap();
    fixture_executor(&mut db, &f, 1_000_000, false).finish().unwrap();
    assert_eq!(fixture_state_root(&db), fixture_state_root(&reference));
    assert_eq!(fixture_state_root(&db), f["stateRoot"].as_str().unwrap().parse::<B256>().unwrap());
}

#[test]
fn call_tree_preserves_nested_calls_and_discards_failed_execution() {
    let f = fixture();
    let signed = fixture_tx(&f["transactions"][0]);
    let sender = signed.signer();
    let mut body = signed.inner().as_eip8430().unwrap().body().clone();
    body.payer = op_alloy::consensus::transaction::eip8430::Payer::Open;
    let effective_limit = body.effective_gas_limit().unwrap();
    let a = Address::repeat_byte(0x55);
    let b = Address::repeat_byte(0x66);
    let c = Address::repeat_byte(0x77);
    let call = |to| Call { to, value: U256::ZERO, data: Bytes::new() };
    body.calls = vec![vec![call(a)], vec![call(b)]].try_into().unwrap();
    let tx = crate::tx::simulation_eip8430_tx_env(body, Some(sender), None, None).unwrap();
    let env = fixture_env(&f, 1_000_000, ActivateAt(0));
    let mut db = fixture_db(&f);
    // CALL C from A, then STOP. B returns one byte of revert data.
    let mut forward = vec![0x5f, 0x5f, 0x5f, 0x5f, 0x5f, 0x73];
    forward.extend_from_slice(c.as_slice());
    forward.extend_from_slice(&[0x5a, 0xf1, 0x50, 0x00]);
    db.insert_account(a, AccountInfo::default().with_code(Bytecode::new_legacy(forward.into())));
    db.insert_account(
        b,
        AccountInfo::default()
            .with_code(Bytecode::new_legacy(alloy_primitives::hex!("602a5f5360015ffd").into())),
    );
    let factory = OpEvmFactory::<OpTx>::default();
    let rejected = trace_transaction(tx.clone(), call_inspector(), |tx, tracer| {
        factory.create_evm_with_inspector(&mut db, env.clone(), tracer).transact_raw(tx)
    });
    assert!(rejected.is_err());
    let (result, tracer) = trace_transaction(tx, call_inspector(), |tx, tracer| {
        factory
            .for_rpc_simulation()
            .create_evm_with_inspector(&mut db, env, tracer)
            .transact_raw(tx)
    })
    .unwrap();
    let frame =
        tracer.geth_builder().geth_call_traces(Default::default(), result.result.tx_gas_used());
    assert!(frame.error.is_some());
    assert_eq!(frame.gas, U256::from(effective_limit));
    assert_eq!(frame.input, Bytes::new());
    assert_eq!(frame.output, Some(Bytes::from_static(&[0x2a])));
    assert_eq!(frame.calls.len(), 2);
    assert_eq!(frame.calls[0].to, Some(a));
    assert_eq!(frame.calls[0].calls[0].to, Some(c));
    assert_eq!(frame.calls[1].to, Some(b));
    let paths = tracer
        .into_parity_builder()
        .into_transaction_traces()
        .into_iter()
        .map(|t| t.trace_address)
        .collect::<Vec<_>>();
    assert_eq!(paths, vec![vec![], vec![0], vec![0, 0], vec![1]]);
}

#[test]
fn canonical_block_refund_reaches_call_tree() {
    let f = fixture();
    let signed = fixture_tx(&f["transactions"][1]);
    let mut db = fixture_db(&f);
    let tx = OpTx::from_recovered_tx(signed.inner(), signed.signer());
    let (result, mut tracer) = trace_transaction(tx, call_inspector(), |_, tracer| {
        let env = fixture_env(&f, 1_000_000, ActivateAt(0));
        let evm = OpEvmFactory::<OpTx>::default().create_evm_with_inspector(&mut db, env, tracer);
        let mut block = OpBlockExecutor::new(
            evm,
            OpBlockExecutionCtx::default(),
            ActivateAt(0),
            OpAlloyReceiptBuilder::default(),
        );
        block.apply_pre_execution_changes()?;
        block.set_post_exec_mode(PostExecMode::Verify(PostExecPayload {
            version: 1,
            block_number: 1,
            gas_refund_entries: vec![SDMGasEntry { index: 0, gas_refund: 100 }],
        }));
        let outcome = block.execute_transaction_without_commit(&signed)?;
        assert_eq!(outcome.canonical_gas_used + 100, outcome.evm_gas_used);
        Ok::<_, BlockExecutionError>(outcome.inner.result)
    })
    .unwrap();
    let used = result.result.tx_gas_used();
    assert_eq!(tracer.traces().nodes()[0].trace.gas_used, used + 100);
    tracer.set_transaction_gas_used(used);
    assert_eq!(tracer.traces().nodes()[0].trace.gas_used, used);
    assert_eq!(
        tracer.geth_builder().geth_call_traces(Default::default(), used).gas_used,
        U256::from(used)
    );
}

#[test]
fn ordinary_call_tree_matches_upstream_inspector() {
    let f = fixture();
    let sender = fixture_tx(&f["transactions"][0]).signer();
    let to = Address::repeat_byte(0x55);
    let tx = recovered_legacy_from(
        sender,
        TxLegacy {
            chain_id: Some(1337),
            gas_price: 123,
            gas_limit: 100_000,
            to: TxKind::Call(to),
            ..Default::default()
        },
    );
    let tx = OpTx::from_recovered_tx(tx.inner(), sender);
    let env = fixture_env(&f, 1_000_000, ActivateAt(0));
    let factory = OpEvmFactory::<OpTx>::default();
    let mut reference_db = fixture_db(&f);
    let mut upstream = call_inspector();
    let reference = factory
        .create_evm_with_inspector(&mut reference_db, env.clone(), &mut upstream)
        .transact_raw(tx.clone())
        .unwrap();
    let mut db = fixture_db(&f);
    let (result, tracer) = trace_transaction(tx, call_inspector(), |tx, tracer| {
        factory.create_evm_with_inspector(&mut db, env, tracer).transact_raw(tx)
    })
    .unwrap();
    assert_eq!(result, reference);
    assert_eq!(tracer.traces(), upstream.traces());
    assert_eq!(tracer.traces().nodes()[0].trace.address, to);
}

#[test]
fn flat_call_tracer_respects_precompile_filter_and_reindexes_siblings() {
    let f = fixture();
    let mut body = fixture_tx(&f["transactions"][0]).inner().as_eip8430().unwrap().body().clone();
    let identity = Address::with_last_byte(4);
    let target = Address::repeat_byte(0x55);
    let call = |to| Call { to, value: U256::ZERO, data: Bytes::new() };
    body.calls = vec![vec![call(identity), call(target)]].try_into().unwrap();
    let signed = acceptance::sign_body(body);
    let tx = OpTx::from_recovered_tx(signed.inner(), signed.signer());
    for include in [false, true] {
        let mut db = fixture_db(&f);
        let env = fixture_env(&f, 1_000_000, ActivateAt(0));
        let config = TracingInspectorConfig::from_flat_call_config(&Default::default())
            .set_exclude_precompile_calls(!include);
        let (_, tracer) =
            trace_transaction(tx.clone(), TracingInspector::new(config), |tx, tracer| {
                OpEvmFactory::<OpTx>::default()
                    .create_evm_with_inspector(&mut db, env, tracer)
                    .transact_raw(tx)
            })
            .unwrap();
        let rows =
            tracer.into_parity_builder().into_localized_transaction_traces(Default::default());
        let paths = rows.iter().map(|t| t.trace.trace_address.as_slice()).collect::<Vec<_>>();
        let expected: &[&[usize]] = if include { &[&[], &[0], &[1]] } else { &[&[], &[0]] };
        assert_eq!(paths, expected);
        assert_eq!(rows[0].trace.subtraces, rows.len() - 1);
        assert_eq!(rows.last().unwrap().trace.action.as_call().unwrap().to, target);
    }
}

#[test]
fn js_mux_and_selector_traces_share_the_native_transaction_root() {
    use revm_inspectors::tracing::{FourByteInspector, MuxInspector, js::JsInspector};
    use serde_json::json;

    let f = fixture();
    let a = Address::repeat_byte(0x55);
    let b = Address::repeat_byte(0x66);
    let c = Address::repeat_byte(0x77);
    let call = |to, selector: [u8; 4]| Call {
        to,
        value: U256::ZERO,
        data: Bytes::copy_from_slice(&selector),
    };
    let mut body = fixture_tx(&f["transactions"][0]).inner().as_eip8430().unwrap().body().clone();
    body.calls = vec![vec![call(a, [0xaa; 4])], vec![call(b, [0xbb; 4])]].try_into().unwrap();
    let signed = acceptance::sign_body(body);
    let tx = OpTx::from_recovered_tx(signed.inner(), signed.signer());
    let mut db = fixture_db(&f);
    // A writes slot zero and calls C. B writes slot zero and reverts.
    let mut forward = vec![0x60, 1, 0x5f, 0x55, 0x5f, 0x5f, 0x5f, 0x5f, 0x5f, 0x73];
    forward.extend_from_slice(c.as_slice());
    forward.extend_from_slice(&[0x5a, 0xf1, 0x50, 0x00]);
    for (target, code) in [
        (a, Bytes::from(forward)),
        (c, Bytes::from_static(&[0x00])),
        (b, Bytes::from_static(&[0x60, 1, 0x5f, 0x55, 0x5f, 0x5f, 0xfd])),
    ] {
        db.insert_account(target, AccountInfo::default().with_code(Bytecode::new_legacy(code)));
    }
    let factory = OpEvmFactory::<OpTx>::default();
    let env = fixture_env(&f, 1_000_000, ActivateAt(0));
    let mut inspector = call_inspector();
    let result = factory
        .create_evm_with_inspector(&mut db, env.clone(), &mut inspector)
        .transact_raw(tx.clone())
        .unwrap();
    assert!(!result.result.is_success());
    let tree =
        inspector.geth_builder().geth_call_traces(Default::default(), result.result.tx_gas_used());
    assert!(tree.input.is_empty());
    assert_eq!(tree.calls.len(), 2);
    assert_eq!(tree.calls[0].calls[0].to, Some(c));
    assert!(tree.calls[1].error.is_some());

    // The synthetic root has no opcodes. The RPC formatter can traverse the recorded
    // steps on the real children without inventing a CALL opcode on the root.
    let mut steps = TracingInspector::new(TracingInspectorConfig::default_geth());
    let stepped = factory
        .create_evm_with_inspector(&mut db, env.clone(), &mut steps)
        .transact_raw(tx.clone())
        .unwrap();
    assert_eq!(stepped, result);
    let nodes = steps.traces().nodes();
    assert!(nodes[0].trace.steps.is_empty());
    assert_eq!(nodes[0].children, vec![1, 3]);
    assert_eq!(nodes[1].children, vec![2]);
    assert!(nodes[1..].iter().all(|node| !node.trace.steps.is_empty()));
    assert_eq!(nodes.iter().map(|n| n.trace.depth).collect::<Vec<_>>(), vec![0, 1, 2, 1]);

    let mut mux = MuxInspector::try_from_config(
        serde_json::from_value(json!({
            "callTracer": {}, "4byteTracer": null, "prestateTracer": {"diffMode": true}
        }))
        .unwrap(),
    )
    .unwrap();
    let inspected = factory
        .create_evm_with_inspector(&mut db, env.clone(), &mut mux)
        .transact_raw(tx.clone())
        .unwrap();
    assert_eq!(inspected, result);
    let frame =
        serde_json::to_value(mux.try_into_mux_frame(&result, &db, Default::default()).unwrap())
            .unwrap();
    assert_eq!(frame["callTracer"], serde_json::to_value(tree).unwrap());
    assert_eq!(frame["4byteTracer"], json!({"0xaaaaaaaa-0": 1, "0xbbbbbbbb-0": 1}));
    let post = frame["prestateTracer"]["post"].as_object().unwrap();
    assert_eq!(
        post[&format!("{a:#x}")]["storage"][format!("{:#x}", B256::ZERO)],
        json!(format!("{:#x}", B256::with_last_byte(1)))
    );
    assert!(!post.contains_key(&format!("{b:#x}")));

    let mut selectors = FourByteInspector::default();
    let inspected = factory
        .create_evm_with_inspector(&mut db, env.clone(), &mut selectors)
        .transact_raw(tx.clone())
        .unwrap();
    assert_eq!(inspected, result);
    assert_eq!(selectors.inner().len(), 2);
    for (key, count) in selectors.inner() {
        assert_eq!(frame["4byteTracer"][format!("{:#x}-{}", key.0, key.1)], *count);
    }

    let mut js = JsInspector::new(
        r#"({
        events: [], depths: [],
        enter: function(f) { this.events.push(toHex(f.getTo())); },
        exit: function(f) { this.events.push(f.getError() ? "revert" : "ok"); },
        step: function(log) {
            let d = log.getDepth();
            if (this.depths[this.depths.length - 1] !== d) this.depths.push(d);
        },
        fault: function() {},
        result: function() { return [this.events, this.depths]; }
    })"#
        .into(),
        json!({}),
    )
    .unwrap();
    let inspected = factory
        .create_evm_with_inspector(&mut db, env.clone(), &mut js)
        .transact_raw(tx.clone())
        .unwrap();
    assert_eq!(inspected, result);
    assert_eq!(
        js.json_result(inspected, &tx, &env.block_env, &db).unwrap(),
        json!([[a, c, "ok", "ok", b, "revert"], [2, 3, 2]])
    );
}
