use super::*;
use alloy_eips::eip2718::Decodable2718;
use alloy_primitives::Log;
use base_common_consensus::{BaseReceiptEnvelope, OpTxType};

pub(super) fn time_cases(alice: &Account) -> (Vec<Value>, Vec<Value>) {
    let ordinary = body(U256::ZERO, None, None);
    let mut named = ordinary.clone();
    named.sender = Some(alice.address);
    let mut controls = vec![
        vector("ordinary-seconds", ordinary.clone(), alice, alice),
        vector("ordinary-named", named, alice, alice),
    ];
    for (id, key, end_ms) in [
        ("ordinary-ms", U256::ZERO, 15_000),
        ("max-ms", U256::MAX, 15_000),
        ("max-25s", U256::MAX, 25_000),
        ("max-30s", U256::MAX, 30_000),
        ("max-30s-plus-1ms", U256::MAX, 30_001),
    ] {
        let mut tx = body(key, None, None);
        tx.valid_after *= 1000;
        tx.valid_before = BLOCK_TIME_S * 1000 + end_ms;
        controls.push(vector(id, tx, alice, alice));
    }

    let mut checks = Vec::new();
    let mut observe = |id: &str, offset_s: i64, consensus: bool, pool: bool| {
        checks.push(json!({"transaction": id, "blockTimestampSeconds":
            BLOCK_TIME_S.checked_add_signed(offset_s).unwrap(),
            "consensusTimeValid": consensus, "poolTimeValid": pool}));
    };
    for id in ["ordinary-seconds", "ordinary-ms", "AM", "max-ms"] {
        observe(id, -2, false, false);
        observe(id, -1, true, true);
        observe(id, 0, true, true);
        let ordinary = id.starts_with("ordinary");
        observe(id, 15, ordinary, ordinary);
        observe(id, 16, false, false);
    }
    observe("max-25s", 0, true, false);
    observe("max-25s", 5, true, true);
    observe("max-30s", 0, true, false);
    observe("max-30s-plus-1ms", 0, false, false);
    observe("max-30s-plus-1ms", 1, true, false);
    (controls, checks)
}

pub(super) fn receipts() -> Vec<Value> {
    let phase_logs: Vec<Vec<Log>> = [1u8, 2]
        .into_iter()
        .map(|n| {
            vec![
                Log::new(
                    Address::repeat_byte(n),
                    vec![B256::repeat_byte(n + 16)],
                    Bytes::from(vec![n, 0]),
                )
                .unwrap(),
            ]
        })
        .collect();
    let mut results = Vec::new();
    for (id, tx_id, phases, committed, cumulative) in [
        ("full", "D7", phase_logs.as_slice(), 2, 90_000),
        ("partial", "D7", phase_logs.as_slice(), 1, 85_000),
        ("empty", "A0", &[][..], 0, 17_220),
    ] {
        let logs: Vec<_> = phases.iter().take(committed).flatten().collect();
        let status = phases.len() == committed;
        let envelope = BaseReceiptEnvelope::from_parts(
            status,
            cumulative,
            logs.iter().copied(),
            OpTxType::Base,
            None,
            None,
            committed as u64,
        );
        let BaseReceiptEnvelope::Base(ref receipt) = envelope else { unreachable!() };
        receipt.receipt.validate_committed_phases(phases.len()).unwrap();
        let raw = Bytes::from(envelope.encoded_2718());
        let mut input = raw.as_ref();
        assert_eq!(BaseReceiptEnvelope::decode_2718(&mut input).unwrap(), envelope);
        assert!(input.is_empty());
        results.push(json!({"id": id, "transaction": tx_id, "phaseLogs": phases,
            "committedPhases": committed, "status": status, "cumulativeGasUsed": cumulative,
            "logs": logs, "logsBloom": receipt.logs_bloom, "raw": raw}));
    }
    results
}
