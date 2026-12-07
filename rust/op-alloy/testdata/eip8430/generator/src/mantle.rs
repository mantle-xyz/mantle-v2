use super::*;

fn mapping(key: B256, root: B256) -> B256 {
    let mut preimage = [0; 64];
    preimage[..32].copy_from_slice(key.as_slice());
    preimage[32..].copy_from_slice(root.as_slice());
    keccak256(preimage)
}

pub(super) fn slots() -> Value {
    let namespace = "mantle.nonce_manager";
    let seed = U256::from_be_bytes(keccak256(namespace).0) - U256::ONE;
    let root = U256::from_be_bytes(keccak256(seed.to_be_bytes::<32>()).0) & !U256::from(255);
    let slot = |offset: u8| B256::from(root + U256::from(offset));
    let sender = Address::repeat_byte(0x11);
    let key = U256::from(7);
    let replay = B256::repeat_byte(0x22);
    let index = 59_999u32;
    json!({"address": "0x813000000000000000000000000000000000aa01", "namespace": namespace,
        "capacity": 60_000, "laneRoot": slot(0), "seenRoot": slot(1), "ringRoot": slot(2),
        "pointerSlot": slot(3), "lane": {"sender": sender, "key": key,
            "slot": mapping(key.into(), mapping(sender.into_word(), slot(0)))},
        "seen": {"replayId": replay, "slot": mapping(replay, slot(1))},
        "ring": {"index": index, "nextIndex": 0, "slot": mapping(U256::from(index).into(), slot(2))}})
}

pub(super) fn settlements() -> Vec<Value> {
    // Independent hand-sized TD §3.3 examples. The Arsia L1 quote is an input.
    let mut cases = Vec::new();
    for (id, committed, floor, refunds) in [
        ("success", 2, 32_000, [14_000i64, -2_000]),
        ("partial-floor", 1, 48_000, [12_000, 8_000]),
        ("revert", 0, 32_000, [12_000, 0]),
    ] {
        let phases = if id == "revert" { 1 } else { 2 };
        let spent = if phases == 1 { vec![20_000] } else { vec![12_000, 8_000] };
        let intrinsic = 30_000;
        let gross: u64 = intrinsic + spent.iter().sum::<u64>();
        let refund = (refunds[..committed].iter().sum::<i64>().max(0) as u64).min(gross / 5);
        let used = (gross - refund).max(floor) + 5_100;
        let effective_limit = 85_100u64;
        let price = 3;
        let l1 = 700;
        let operator = |gas| gas * 100 + 9;
        let execution_precharge = effective_limit * price;
        let precharge = execution_precharge + l1 + operator(effective_limit);
        let cost = used * price + l1 + operator(used);
        cases.push(json!({"id": id, "committedPhases": committed, "phaseGasSpent": spent,
            "phaseRefundCounters": refunds[..phases], "senderIntrinsic": intrinsic, "senderFloor": floor,
            "gasLimit": 80_000, "payerAuthCost": 5_100, "baseFee": 2, "tipCap": 1, "feeCap": 5,
            "l1Fee": l1, "operatorScalar": 1, "operatorConstant": 9,
            "expected": {"effectiveGasLimit": effective_limit, "gross": gross, "refundCap": gross / 5,
                "refundGas": refund, "gasUsed": used, "effectiveGasPrice": price,
                "executionPrecharge": execution_precharge, "executionRefund": (effective_limit-used)*price,
                "requiredBalance": effective_limit*5 + l1 + operator(effective_limit),
                "payerPrecharge": precharge, "payerRefund": precharge-cost, "payerNetCost": cost,
                "baseFeeVault": used*2, "beneficiary": used, "l1FeeVault": l1,
                "operatorFeeVault": operator(used), "senderNetFee": 0}}));
    }
    cases
}
