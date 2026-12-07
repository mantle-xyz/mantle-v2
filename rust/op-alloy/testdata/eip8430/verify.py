"""Check the P0 vectors from their JSON fields using Python and Foundry cast."""

import json
import subprocess
from functools import lru_cache
from pathlib import Path


@lru_cache(maxsize=None)
def cast(*args):
    return subprocess.check_output(["cast", *args], text=True).strip()


def quantity(value):
    number = int(value, 16)
    return "0x" + number.to_bytes((number.bit_length() + 7) // 8, "big").hex()


def rlp(fields):
    return cast("to-rlp", json.dumps(fields))


def digest(prefix, fields):
    return cast("keccak", prefix + rlp(fields)[2:])


ORDER = 0xfffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141
MAX_KEY = 2**256 - 1


def strict_signature(auth, named):
    blob = bytes.fromhex(auth[2:])
    if named:
        assert len(blob) == 85 and blob[:20] == (1).to_bytes(20, "big")
        blob = blob[20:]
    assert len(blob) == 65 and blob[64] in (27, 28)
    assert 0 < int.from_bytes(blob[:32], "big") < ORDER
    assert 0 < int.from_bytes(blob[32:64], "big") <= ORDER // 2
    return blob


def verify_auth(auth, named, digest_value, address):
    blob = strict_signature(auth, named)
    cast("wallet", "verify", "--address", address, "--no-hash", digest_value, "0x" + blob.hex())


def verify_transaction(v):
    b = v["body"]
    sender, payer = v["resolvedSender"], v["resolvedPayer"]
    changes = [[quantity(c["type"]), c["target"]] for c in b["accountChanges"]]
    calls = [[[c["to"], quantity(c["value"]), c["data"]] for c in phase] for phase in b["calls"]]
    quantities = ["nonceKey", "nonce", "validAfter", "validBefore", "maxPriorityFeePerGas",
                  "maxFeePerGas", "gas"]
    fields = [quantity(b["chainId"]), b["sender"] or "0x", *(quantity(b[k]) for k in quantities),
              changes, calls, b["metadata"], b["payer"] or "0x"]
    assert len(fields) == 13
    assert v["raw"] == "0x79" + rlp([*fields, v["senderAuth"], v["payerAuth"]])[2:]
    assert v["txHash"] == cast("keccak", v["raw"])
    assert v["senderSignatureHash"] == digest("0x7900", fields)
    assert b["sender"] in (None, sender)
    verify_auth(v["senderAuth"], b["sender"] is not None, v["senderSignatureHash"], sender)
    fields[1] = sender
    if b["payer"] is None:
        assert v["payerAuth"] == "0x" and v["payerSignatureHash"] is None and payer == sender
    else:
        assert b["payer"] in ("0x00", payer)
        assert v["payerSignatureHash"] == digest("0x7901", fields)
        verify_auth(v["payerAuth"], b["payer"] != "0x00", v["payerSignatureHash"], payer)
    key = int(b["nonceKey"], 16)
    if key == MAX_KEY:
        assert v["replayId"] == digest("0x7902", [fields[i] for i in (0, 1, 4, 5, 9, 10, 11, 12)])
    else:
        assert v["replayId"] is None

    gas = v["gas"]
    payload = b"".join(bytes.fromhex(rlp(field)[2:]) for field in fields[9:12])
    tokens = payload.count(0) + 4 * (len(payload) - payload.count(0))
    flat = [call for phase in b["calls"] for call in phase]
    access = 2600 if b["payer"] not in (None, sender) else 0
    first = 2600 if flat and flat[0]["to"] != sender else 0
    value_gas = 6000 * sum(c["to"] != sender and int(c["value"], 16) != 0 for c in flat)
    common = 12000 + 5100 + first + access + value_gas
    nonce_gas = 0
    if key == MAX_KEY:
        nonce_gas = 13000
    elif key:
        nonce_gas = 22100 if int(b["nonce"], 16) == 0 else 5000
    change_gas = 4600 * len(changes)
    payer_gas = 5100 if b["payer"] is not None else 0
    assert gas == {
        "base": 12000, "senderAuth": 5100, "payerAuth": payer_gas, "firstCall": first,
        "senderAccount": access, "nonceKey": nonce_gas, "valueTransfer": value_gas,
        "accountChanges": change_gas, "payload": 4 * tokens, "payloadFloor": 10 * tokens,
        "senderIntrinsic": common + 4 * tokens + nonce_gas + change_gas,
        "senderFloor": common + 10 * tokens, "effectiveGasLimit": int(b["gas"], 16) + payer_gas,
    }


def normalize_hex(value):
    if isinstance(value, list):
        return [normalize_hex(item) for item in value]
    if isinstance(value, dict):
        return {key: normalize_hex(item) for key, item in value.items()}
    return value.lower() if isinstance(value, str) and value.startswith("0x") else value


def indexed(cases):
    result = {case["id"]: case for case in cases}
    assert len(result) == len(cases), "duplicate case ID"
    return result


def verify_suite(data):
    if not __debug__:
        raise RuntimeError("Run the verifier with Python assertions enabled")
    data = normalize_hex(data)
    assert data["version"] == 1
    assert data["baseCommit"] == "a3ea2432f6037b12ed6573f99e4a7391579fcd31"
    assert data["blockTimestampSeconds"] == 1_800_000_000
    matrix = {v["id"]: v for v in data["transactions"]}
    assert len(data["transactions"]) == 12
    assert set(matrix) == {mode + lane for mode in "ABCD" for lane in "07M"}
    alice, bob = (data["accounts"][name] for name in ("alice", "bob"))
    for name, v in matrix.items():
        assert v["body"]["payer"] == {"A": None, "B": "0x00", "C": alice, "D": bob}[name[0]]
        assert int(v["body"]["nonceKey"], 16) == {"0": 0, "7": 7, "M": MAX_KEY}[name[1]]
        assert int(v["body"]["chainId"], 16) == 1337
    signed = indexed(data["transactions"] + data["relatedTransactions"] + data["boundaryTransactions"])
    for v in signed.values():
        try:
            verify_transaction(v)
        except (AssertionError, subprocess.CalledProcessError) as err:
            raise RuntimeError(f"Vector {v['id']} failed") from err
    assert matrix["B0"]["resolvedPayer"] == matrix["C0"]["resolvedPayer"] == alice
    assert dict(matrix["B0"]["body"], payer=alice) == matrix["C0"]["body"]
    bm = matrix["BM"]
    related = {v["id"]: v for v in data["relatedTransactions"]}
    assert set(related) == {"BM-carol", "BM-repriced"}
    other = related["BM-carol"]
    repriced = related["BM-repriced"]
    assert bm["body"] == other["body"] and bm["senderAuth"] == other["senderAuth"]
    assert bm["resolvedPayer"] == bob and other["resolvedPayer"] == data["accounts"]["carol"]
    assert int(repriced["body"]["maxFeePerGas"], 16) > int(bm["body"]["maxFeePerGas"], 16)
    assert len({v["txHash"] for v in (bm, other, repriced)}) == 3
    assert bm["replayId"] == other["replayId"] == repriced["replayId"]
    verify_times(data, signed)
    verify_rejections(data["invalidTransactions"], signed, data["accounts"])
    verify_receipts(data["receipts"], matrix)
    verify_slots(data["nonceManager"])
    verify_settlements(data["settlements"])
    print(f"Verified {len(signed)} signed transactions, {len(data['timeChecks'])} time checks, "
          f"{len(data['invalidTransactions'])} rejections, {len(data['receipts'])} receipts, "
          f"Nonce Manager slots and {len(data['settlements'])} settlements")


def milliseconds(raw):
    value = int(raw, 16)
    return value * 1000 if value < 10**11 else value


def verify_times(data, signed):
    for seconds, millis in [("ordinary-seconds", "ordinary-ms"), ("AM", "max-ms")]:
        a, b = signed[seconds], signed[millis]
        body = a["body"].copy()
        for field in ("validAfter", "validBefore"):
            body[field] = hex(int(body[field], 16) * 1000)
        assert body == b["body"]
        assert a["senderSignatureHash"] != b["senderSignatureHash"] and a["txHash"] != b["txHash"]
        if seconds == "AM":
            assert a["replayId"] != b["replayId"]

    observed = set()
    base = data["blockTimestampSeconds"]
    for case in data["timeChecks"]:
        tx = case["transaction"]
        now = case["blockTimestampSeconds"] * 1000
        b = signed[tx]["body"]
        start, end = (milliseconds(b[k]) for k in ("validAfter", "validBefore"))
        valid = now >= start and (not end or now <= end)
        nonce_free = int(b["nonceKey"], 16) == MAX_KEY
        if nonce_free:
            valid = valid and now < end <= now + 30_000
        assert case["consensusTimeValid"] is valid, case
        assert case["poolTimeValid"] is (valid and (not nonce_free or end <= now + 20_000)), case
        observed.add((tx, case["blockTimestampSeconds"] - base))
    required = {(tx, t) for tx in ("ordinary-seconds", "ordinary-ms", "AM", "max-ms")
                for t in (-2, -1, 0, 15, 16)}
    required.update({("max-25s", 0), ("max-25s", 5), ("max-30s", 0),
                     ("max-30s-plus-1ms", 0), ("max-30s-plus-1ms", 1)})
    assert len(observed) == len(data["timeChecks"]) and observed == required
    for name, delta in [("ordinary-seconds", 15_000), ("AM", 15_000), ("max-25s", 25_000),
                        ("max-30s", 30_000), ("max-30s-plus-1ms", 30_001)]:
        assert milliseconds(signed[name]["body"]["validBefore"]) == base * 1000 + delta


def wire_fields(raw):
    assert raw.startswith("0x79")
    fields = json.loads(cast("from-rlp", "0x" + raw[4:]))
    assert len(fields) == 15
    assert raw == "0x79" + rlp(fields)[2:]
    return fields


def verify_rejections(cases, signed, accounts):
    target, zero = "0x" + "55" * 20, "0x" + "00" * 20
    decode = {
        "nonzero-one-byte-payer": (12, "0x01"), "chain-id-leading-zero": (0, "0x000539"),
        "two-delegations": (9, [["0x01", target], ["0x01", zero]]),
        "zero-address-payer": (12, zero), "1025-phases": (10, [[] for _ in range(1025)]),
        **{f"delegation-type-{tag}": (9, [[f"0x0{tag}", target]]) for tag in (2, 3)},
    }
    for role, index, address in [("sender", 1, accounts["alice"]), ("payer", 12, accounts["bob"])]:
        decode[f"{role}-address-19"] = (index, address[:-2])
        decode[f"{role}-address-21"] = (index, address + "00")
    consensus = {"chain-id-5000": (0, "0x1388"), "max-nonzero-sequence": (3, "0x01"),
                 "max-no-expiry": (5, "0x"), "lane-with-delegation": (9, [["0x01", target]])}
    auth_ids = {"implicit-with-payer-auth", "named-payer-mismatch", "payer-wrong-domain"}
    auth_ids.update({"named-sender-bare-auth", "recovered-sender-prefixed-auth",
                     "named-payer-bare-auth", "open-payer-prefixed-auth"})
    for role in ("sender", "payer"):
        auth_ids.update({f"wrong-named-{role}-prefix", f"{role}-noncanonical-v", f"{role}-high-s"})
        auth_ids.update(f"{role}-length-{n}" for n in (64, 66, 84, 86))
    assert set(indexed(cases)) == decode.keys() | consensus.keys() | auth_ids | {"trailing-byte"}

    for case in cases:
        name = case["id"]
        source = signed[case["source"]]
        stage = case["mantleRejectAt"]
        if name == "trailing-byte":
            assert stage == "decode" and case["raw"] == source["raw"] + "00", name
            continue
        original, fields = wire_fields(source["raw"]), wire_fields(case["raw"])
        if name in auth_ids:
            assert stage == "authorization", name
            verify_auth_fault(name, source, original, fields, accounts)
            continue
        assert stage == ("decode" if name in decode else "consensus"), name
        index, expected = (decode if name in decode else consensus)[name]
        assert [i for i in range(13) if fields[i] != original[i]] == [index], name
        assert fields[index] == expected, name
        if name == "chain-id-leading-zero":
            assert fields[0] == "0x00" + original[0][2:] and int(original[0], 16) == 1337
        if name in ("zero-address-payer", "nonzero-one-byte-payer"):
            assert original[12] == "0x00"
        if "-address-" in name and name.endswith(("-19", "-21")):
            assert original[index] == (accounts["alice"] if index == 1 else accounts["bob"])
        if original[14] != "0x":
            payer_body = list(fields[:13])
            payer_body[1] = source["resolvedSender"]
            verify_auth(fields[14], original[12] != "0x00", digest("0x7901", payer_body), source["resolvedPayer"])
        else:
            assert fields[14] == original[14] == "0x", name
        verify_auth(fields[13], fields[1] != "0x", digest("0x7900", fields[:13]), source["resolvedSender"])
        if stage == "consensus":
            assert consensus_faults(fields) == {name}, name
            assert not consensus_faults(original), name
        if name.startswith("max-"):
            assert int(fields[2], 16) == MAX_KEY, name
        if name == "lane-with-delegation":
            assert 0 < int(fields[2], 16) < MAX_KEY and case["simulationError"] == "invalidParams"
        if name == "chain-id-5000":
            assert original[0] == quantity(hex(1337))


def consensus_faults(fields):
    key = int(fields[2][2:] or "0", 16)
    faults = set()
    if fields[0] != quantity(hex(1337)):
        faults.add("chain-id-5000")
    if key == MAX_KEY and fields[3] != "0x":
        faults.add("max-nonzero-sequence")
    if key == MAX_KEY and fields[5] == "0x":
        faults.add("max-no-expiry")
    if key and fields[9]:
        faults.add("lane-with-delegation")
    return faults


def verify_auth_fault(name, source, original, fields, accounts):
    index = 13 if "sender" in name else 14
    assert [i for i in range(15) if fields[i] != original[i]] == [index], name
    before, after = (bytes.fromhex(row[index][2:]) for row in (original, fields))
    mode_mismatch = name.endswith(("-bare-auth", "-prefixed-auth"))
    named = original[1] != "0x" if index == 13 else original[12] != "0x00"
    if mode_mismatch or name.endswith(("-prefix", "-noncanonical-v", "-high-s")) or "-length-" in name:
        try:
            strict_signature(fields[index], named)
        except AssertionError:
            pass
        else:
            raise AssertionError(f"Strict k1 check accepted {name}")
    if mode_mismatch:
        assert named == name.endswith("-bare-auth")
        if index == 14:
            assert original[12] == (source["resolvedPayer"] if named else "0x00")
        prefix = (1).to_bytes(20, "big")
        assert after == (before[20:] if named else prefix + before)
        # Under the opposite mode the same signature must verify for the original signer.
        role = "sender" if index == 13 else "payer"
        verify_auth(fields[index], not named, source[role + "SignatureHash"],
                    source["resolvedSender" if index == 13 else "resolvedPayer"])
    elif "-length-" in name:
        size = int(name.split("-")[-1])
        assert len(after) == size and abs(size - len(before)) == 1
        assert after == (before[:-1] if size < len(before) else before + b"\0")
    elif name.endswith("-prefix"):
        assert before[:20] == (1).to_bytes(20, "big")
        assert after == (2).to_bytes(20, "big") + before[20:]
    elif name.endswith("-noncanonical-v"):
        assert after == before[:-1] + bytes([before[-1] - 27])
    elif name.endswith("-high-s"):
        high = int.from_bytes(after[-33:-1], "big")
        assert high > ORDER // 2 and high + int.from_bytes(before[-33:-1], "big") == ORDER
        assert after[:-33] == before[:-33] and after[-1] == 55 - before[-1]
    elif name == "implicit-with-payer-auth":
        assert fields[12] == "0x" and not before
        payer_body = list(fields[:13])
        payer_body[1] = source["resolvedSender"]
        verify_auth(fields[14], False, digest("0x7901", payer_body), source["resolvedSender"])
    else:
        assert fields[12] == source["resolvedPayer"] == accounts["bob"]
        wrong_signer = name == "named-payer-mismatch"
        assert wrong_signer or name == "payer-wrong-domain"
        verify_auth(fields[14], True,
                    source["payerSignatureHash"] if wrong_signer else source["senderSignatureHash"],
                    accounts["carol"] if wrong_signer else accounts["bob"])
        # Both have well-formed k1 authorization but fail for the wire payer and correct domain.
        check = subprocess.run(["cast", "wallet", "verify", "--no-hash", "--address", fields[12],
                                source["payerSignatureHash"], "0x" + after[20:].hex()],
                               capture_output=True, text=True)
        assert check.returncode == 1 and "Validation failed" in check.stderr, name
def verify_receipts(cases, matrix):
    expected = {"full": ("D7", 2), "partial": ("D7", 1), "empty": ("A0", 0)}
    assert indexed(cases).keys() == expected.keys()
    for case in cases:
        tx, committed = expected[case["id"]]
        assert case["transaction"] == tx and case["committedPhases"] == committed
        phases = case["phaseLogs"]
        assert len(phases) == len(matrix[tx]["body"]["calls"])
        assert case["status"] is (len(phases) == committed)
        logs = [entry for phase in phases[:committed] for entry in phase]
        assert case["logs"] == logs
        if case["id"] == "partial":
            assert phases[0] and phases[1] and all(log not in logs for log in phases[1])
        bits = 0
        wire_logs = []
        for log in logs:
            for value in [log["address"], *log["topics"]]:
                hashed = bytes.fromhex(cast("keccak", value)[2:])
                for offset in (0, 2, 4):
                    bits |= 1 << (int.from_bytes(hashed[offset:offset + 2], "big") & 2047)
            wire_logs.append([log["address"], log["topics"], log["data"]])
        bloom = "0x" + bits.to_bytes(256, "big").hex()
        assert bloom == case["logsBloom"]
        payload = [quantity(hex(int(case["status"]))), quantity(hex(case["cumulativeGasUsed"])),
                   bloom, wire_logs, quantity(hex(committed))]
        assert case["raw"] == "0x79" + rlp(payload)[2:]


def verify_slots(s):
    def word(n):
        return "0x" + n.to_bytes(32, "big").hex()

    def mapped(key, root):
        return cast("keccak", word(key) + word(root)[2:])

    assert s["address"] == "0x813000000000000000000000000000000000aa01"
    assert s["namespace"] == "mantle.nonce_manager" and s["capacity"] == 60_000
    seed = int(cast("keccak", "0x" + s["namespace"].encode().hex()), 16) - 1
    root = int(cast("keccak", word(seed)), 16) & ~255
    assert [s[k] for k in ("laneRoot", "seenRoot", "ringRoot", "pointerSlot")] == [
        word(root + i) for i in range(4)]
    lane, seen, ring = s["lane"], s["seen"], s["ring"]
    assert int(lane["key"], 16) == 7 and lane["sender"] == "0x" + "11" * 20
    sender_root = mapped(int(lane["sender"], 16), root)
    assert lane["slot"] == mapped(int(lane["key"], 16), int(sender_root, 16))
    assert seen["replayId"] == "0x" + "22" * 32
    assert seen["slot"] == mapped(int(seen["replayId"], 16), root + 1)
    assert ring["slot"] == mapped(ring["index"], root + 2)
    assert ring["index"] == s["capacity"] - 1 and ring["nextIndex"] == (ring["index"] + 1) % s["capacity"]


def verify_settlements(cases):
    assert set(indexed(cases)) == {"success", "partial-floor", "revert"}
    for c in cases:
        count = c["committedPhases"]
        assert len(c["phaseGasSpent"]) == len(c["phaseRefundCounters"])
        expected_counts = {"success": (2, 2), "partial-floor": (1, 2), "revert": (0, 1)}
        assert (count, len(c["phaseGasSpent"])) == expected_counts[c["id"]]
        limit = c["gasLimit"] + c["payerAuthCost"]
        gross = c["senderIntrinsic"] + sum(c["phaseGasSpent"])
        cap = gross // 5
        refund = min(max(0, sum(c["phaseRefundCounters"][:count])), cap)
        used = max(c["senderFloor"], gross - refund) + c["payerAuthCost"]
        assert used == {"success": 45_100, "partial-floor": 53_100, "revert": 55_100}[c["id"]]
        price = min(c["baseFee"] + c["tipCap"], c["feeCap"])
        l1 = c["l1Fee"]
        def operator(gas):
            return gas * c["operatorScalar"] * 100 + c["operatorConstant"]
        precharge = limit * price + l1 + operator(limit)
        returned = (limit - used) * price + operator(limit) - operator(used)
        expected = {
            "effectiveGasLimit": limit, "gross": gross, "refundCap": cap, "refundGas": refund,
            "gasUsed": used, "effectiveGasPrice": price, "executionPrecharge": limit * price,
            "executionRefund": (limit - used) * price, "requiredBalance": limit * c["feeCap"] + l1 + operator(limit),
            "payerPrecharge": precharge, "payerRefund": returned, "payerNetCost": precharge - returned,
            "senderNetFee": 0, "baseFeeVault": used * c["baseFee"], "beneficiary": used * (price - c["baseFee"]),
            "l1FeeVault": l1, "operatorFeeVault": operator(used),
        }
        assert c["expected"] == expected
        assert expected["payerNetCost"] == sum(expected[k] for k in
                                              ("baseFeeVault", "beneficiary", "l1FeeVault", "operatorFeeVault"))


if __name__ == "__main__":
    verify_suite(json.loads(Path(__file__).with_name("v1.json").read_text()))
