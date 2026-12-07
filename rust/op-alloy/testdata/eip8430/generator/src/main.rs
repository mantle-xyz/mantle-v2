use alloy_eips::eip2718::Encodable2718;
use alloy_primitives::{Address, B256, Bytes, U256, keccak256};
use base_common_base_tx::IntrinsicGas;
use base_common_consensus::{
    AccountChange, Call, Delegation, TxBase, TxBaseConstants, TxBaseSigned, TxBaseStructure,
    decode_2718_canonical,
};
use k256::ecdsa::SigningKey;
use serde_json::{Value, json};

const BLOCK_TIME_S: u64 = 1_800_000_000;
const BASE_REV: &str = "a3ea2432f6037b12ed6573f99e4a7391579fcd31";

// Public fixture scalars 1, 2 and 3. The SDK can regenerate each signature.
struct Account {
    key: SigningKey,
    address: Address,
}

impl Account {
    fn fixture(scalar: u8) -> Self {
        let mut bytes = [0u8; 32];
        bytes[31] = scalar;
        let key = SigningKey::from_slice(&bytes).unwrap();
        let address = Address::from_public_key(key.verifying_key());
        Self { key, address }
    }

    fn auth(&self, hash: B256, named: bool) -> Bytes {
        let (sig, recovery) = self.key.sign_prehash_recoverable(hash.as_slice()).unwrap();
        assert!(!recovery.is_x_reduced());
        let mut auth = Vec::new();
        if named {
            auth.extend_from_slice(TxBaseConstants::K1_AUTHENTICATOR.as_slice());
        }
        auth.extend_from_slice(&sig.to_bytes());
        auth.push(27 + u8::from(recovery.is_y_odd()));
        auth.into()
    }
}

fn body(key: U256, payer: Option<Address>, sender: Option<Address>) -> TxBase {
    let recipient = Address::repeat_byte(0x44);
    TxBase {
        chain_id: 1337,
        sender,
        nonce_key: key,
        nonce_sequence: 0,
        valid_after: BLOCK_TIME_S - 1,
        valid_before: BLOCK_TIME_S + 15,
        max_priority_fee_per_gas: 1_000_000,
        max_fee_per_gas: 2_000_000_000,
        gas_limit: 150_000,
        account_changes: Vec::new(),
        calls: vec![
            vec![Call { to: recipient, value: U256::from(42), data: vec![0, 1, 2].into() }],
            vec![Call { to: recipient, value: U256::ZERO, data: Bytes::new() }],
        ],
        metadata: vec![0x01, 0, 0x79].into(),
        payer,
    }
}

fn vector(id: &str, tx: TxBase, sender: &Account, payer: &Account) -> Value {
    let sender_hash = tx.sender_signature_hash();
    let payer_hash = tx.payer.map(|_| tx.payer_signature_hash(sender.address));
    let sender_auth = sender.auth(sender_hash, tx.sender.is_some());
    let payer_auth = match payer_hash {
        Some(hash) => payer.auth(hash, !tx.is_open_payer()),
        None => Bytes::new(),
    };
    let replay_id = (tx.nonce_key == U256::MAX).then(|| tx.replay_id(sender.address));
    let signed = TxBaseSigned::new(tx, sender_auth, payer_auth);
    TxBaseStructure::validate(&signed).unwrap();
    let raw = Bytes::from(signed.encoded_2718());
    let decoded = decode_2718_canonical::<TxBaseSigned>(&raw).unwrap();
    assert_eq!(signed, decoded);
    assert_eq!(*signed.hash(), keccak256(&raw));
    let gas = IntrinsicGas::compute(&signed, sender.address);
    json!({
        "id": id,
        "body": signed.tx(),
        "senderAuth": signed.sender_auth(), "payerAuth": signed.payer_auth(),
        "resolvedSender": sender.address, "resolvedPayer": payer.address,
        "senderSignatureHash": sender_hash, "payerSignatureHash": payer_hash,
        "replayId": replay_id, "raw": raw, "txHash": signed.hash(),
        "gas": {
            "base": gas.base, "senderAuth": gas.sender_auth, "payerAuth": gas.payer_auth_cost,
            "firstCall": gas.first_call, "senderAccount": gas.sender_account,
            "nonceKey": gas.nonce_key, "valueTransfer": gas.value_transfer,
            "accountChanges": gas.account_changes, "payload": gas.payload,
            "payloadFloor": gas.payload_floor, "senderIntrinsic": gas.sender_intrinsic(),
            "senderFloor": gas.sender_floor(),
            "effectiveGasLimit": signed.tx().gas_limit.checked_add(gas.payer_auth_cost).unwrap()
        }
    })
}

fn rejection_cases(alice: &Account) -> Value {
    let mut tx = body(U256::ZERO, None, None);
    tx.account_changes = [Address::repeat_byte(0x55), Address::ZERO]
        .map(|target| AccountChange::Delegation(Delegation { target }))
        .to_vec();
    let auth = alice.auth(tx.sender_signature_hash(), false);
    let double = TxBaseSigned::new(tx, auth, Bytes::new());
    let tx = body(U256::ZERO, None, Some(alice.address));
    let mut auth = alice.auth(tx.sender_signature_hash(), true).to_vec();
    auth[19] = 2;
    let wrong_prefix = TxBaseSigned::new(tx, Bytes::from(auth), Bytes::new());

    for signed in [&double, &wrong_prefix] {
        let decoded = decode_2718_canonical::<TxBaseSigned>(&signed.encoded_2718()).unwrap();
        assert_eq!(decoded, *signed);
        assert!(TxBaseStructure::validate(&decoded).is_err());
    }
    // The Mantle rejection stages are specified by the TD, independently of Base.
    json!([
        {"id": "two-delegations", "raw": Bytes::from(double.encoded_2718()),
         "mantleRejectAt": "decode"},
        {"id": "wrong-named-sender-prefix", "raw": Bytes::from(wrong_prefix.encoded_2718()),
         "mantleRejectAt": "authorization"}
    ])
}

fn vectors() -> Value {
    let alice = Account::fixture(1);
    let bob = Account::fixture(2);
    let carol = Account::fixture(3);
    let mut cases = Vec::new();
    let mut related = Vec::new();
    for (mode, payer_field) in [
        ("A", None),
        ("B", Some(TxBaseConstants::OPEN_PAYER)),
        ("C", Some(alice.address)),
        ("D", Some(bob.address)),
    ] {
        for (lane, key) in [("0", U256::ZERO), ("7", U256::from(7)), ("M", U256::MAX)] {
            let id = format!("{mode}{lane}");
            let named_sender = matches!(id.as_str(), "A7" | "BM" | "CM" | "D0" | "D7");
            let mut tx = body(key, payer_field, named_sender.then_some(alice.address));
            match id.as_str() {
                "A0" => {
                    tx.calls.clear();
                    tx.metadata = Bytes::new();
                }
                "B0" | "C0" => tx.account_changes.push(AccountChange::Delegation(Delegation {
                    target: Address::repeat_byte(0x55),
                })),
                "D0" => tx
                    .account_changes
                    .push(AccountChange::Delegation(Delegation { target: Address::ZERO })),
                "D7" => tx.nonce_sequence = 1,
                _ => {}
            }
            let payer = match tx.payer {
                None => &alice,
                Some(address) if address == alice.address || id == "B0" => &alice,
                Some(_) => &bob,
            };
            if id == "BM" {
                related.push(vector("BM-carol", tx.clone(), &alice, &carol));
                let mut repriced = tx.clone();
                repriced.max_fee_per_gas += 1_000_000;
                related.push(vector("BM-repriced", repriced, &alice, &bob));
            }
            cases.push(vector(&id, tx, &alice, payer));
        }
    }
    json!({
        "version": 1, "baseCommit": BASE_REV, "blockTimestampSeconds": BLOCK_TIME_S,
        "accounts": {"alice": alice.address, "bob": bob.address, "carol": carol.address},
        "transactions": cases, "relatedTransactions": related, "invalidTransactions": rejection_cases(&alice),
    })
}

fn main() {
    println!("{}", serde_json::to_string_pretty(&vectors()).unwrap());
}
