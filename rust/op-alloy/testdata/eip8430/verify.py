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


def verify_auth(auth, named, digest_value, address):
    blob = bytes.fromhex(auth[2:])
    if named:
        assert len(blob) == 85 and blob[:20] == (1).to_bytes(20, "big")
        blob = blob[20:]
    assert len(blob) == 65 and blob[64] in (27, 28)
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
    if key == 2**256 - 1:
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
    if key == 2**256 - 1:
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


def main():
    if not __debug__:
        raise RuntimeError("Run the verifier with Python assertions enabled")
    data = json.loads(Path(__file__).with_name("v1.json").read_text())
    matrix = {v["id"]: v for v in data["transactions"]}
    assert len(data["transactions"]) == 12
    assert set(matrix) == {mode + lane for mode in "ABCD" for lane in "07M"}
    alice, bob = (data["accounts"][name] for name in ("alice", "bob"))
    for name, v in matrix.items():
        assert v["body"]["payer"] == {"A": None, "B": "0x00", "C": alice, "D": bob}[name[0]]
        assert int(v["body"]["nonceKey"], 16) == {"0": 0, "7": 7, "M": 2**256-1}[name[1]]
        assert int(v["body"]["chainId"], 16) == 1337
    for v in data["transactions"] + data["relatedTransactions"]:
        try:
            verify_transaction(v)
        except (AssertionError, subprocess.CalledProcessError) as err:
            raise RuntimeError(f"Vector {v['id']} failed") from err
    assert matrix["B0"]["resolvedPayer"] == matrix["C0"]["resolvedPayer"] == alice
    assert dict(matrix["B0"]["body"], payer=alice) == matrix["C0"]["body"]
    bm = matrix["BM"]
    related = {v["id"]: v for v in data["relatedTransactions"]}
    other = related["BM-carol"]
    repriced = related["BM-repriced"]
    assert bm["body"] == other["body"] and bm["senderAuth"] == other["senderAuth"]
    assert bm["resolvedPayer"] == bob and other["resolvedPayer"] == data["accounts"]["carol"]
    assert int(repriced["body"]["maxFeePerGas"], 16) > int(bm["body"]["maxFeePerGas"], 16)
    assert len({v["txHash"] for v in (bm, other, repriced)}) == 3
    assert bm["replayId"] == other["replayId"] == repriced["replayId"]
    invalid = {v["id"]: v for v in data["invalidTransactions"]}
    double = invalid["two-delegations"]
    prefix = invalid["wrong-named-sender-prefix"]
    for case in (double, prefix):
        assert case["raw"].startswith("0x79")
        fields = json.loads(cast("from-rlp", "0x" + case["raw"][4:]))
        assert len(fields) == 15 and fields[14] == "0x"
        sender_hash = digest("0x7900", fields[:13])
        if case is double:
            assert case["mantleRejectAt"] == "decode" and len(fields[9]) == 2
            assert all(change[0] == "0x01" for change in fields[9])
            verify_auth(fields[13], False, sender_hash, alice)
        else:
            assert case["mantleRejectAt"] == "authorization" and fields[1] == alice
            auth = bytes.fromhex(fields[13][2:])
            assert len(auth) == 85 and auth[:20] == (2).to_bytes(20, "big")
            verify_auth("0x" + auth[20:].hex(), False, sender_hash, alice)
    print("Verified 12 matrix transactions, two nonce-free variants and two rejection fixtures")


if __name__ == "__main__":
    main()
