//! Acceptance tests against the P0 vectors produced by the pinned Base reference.
#![cfg(all(feature = "k256", feature = "serde"))]

use alloy_consensus::{
    Signed, Transaction, TransactionEnvelope, TxLegacy, transaction::SignerRecoverable,
};
use alloy_eips::{Decodable2718, Encodable2718};
use alloy_primitives::{Address, B256, Bytes, Signature, TxKind, U256};
use op_alloy_consensus::{
    decode_2718_canonical,
    transaction::eip8430::{BoundedList, Payer, PaymentMode, SignedEip8430, TxEip8430},
};
use serde::de::DeserializeOwned;
use serde_json::{Value, json};

fn vectors() -> Value {
    serde_json::from_str(include_str!("../../../testdata/eip8430/v1.json")).unwrap()
}

fn field<T: DeserializeOwned>(row: &Value, key: &str) -> T {
    serde_json::from_value(row[key].clone()).unwrap()
}

// Exercise the macro used by both OP envelope families with the workspace's locked Alloy version.
mod probe {
    use super::*;
    #[derive(Debug, Clone, TransactionEnvelope)]
    #[envelope(tx_type_name = ProbeType, typed = ProbeTyped, serde_cfg(feature = "serde"))]
    pub(super) enum ProbeEnvelope {
        #[envelope(ty = 0)]
        Legacy(Signed<TxLegacy>),
        #[envelope(ty = 0x79, typed = TxEip8430)]
        Eip8430(SignedEip8430),
    }
}
use probe::{ProbeEnvelope, ProbeTyped};

#[test]
fn p0_signed_transactions() {
    let vectors = vectors();
    for group in ["transactions", "relatedTransactions", "boundaryTransactions"] {
        for row in vectors[group].as_array().unwrap() {
            let id = &row["id"];
            let raw = field::<Bytes>(row, "raw");
            let tx: SignedEip8430 = decode_2718_canonical(&raw).unwrap();
            let body: TxEip8430 = field(row, "body");
            assert_eq!(tx.body(), &body, "{id}");
            assert_eq!(serde_json::to_value(&body).unwrap(), row["body"], "{id}");
            assert_eq!(tx.sender_auth(), &field::<Bytes>(row, "senderAuth"), "{id}");
            assert_eq!(tx.payer_auth(), &field::<Bytes>(row, "payerAuth"), "{id}");
            assert_eq!(tx.trie_hash(), field::<B256>(row, "txHash"), "{id}");
            assert_eq!(
                tx.body().sender_signature_hash(),
                field::<B256>(row, "senderSignatureHash"),
                "{id}"
            );
            let verified = tx.authorize().unwrap();
            assert_eq!(verified.sender(), field::<Address>(row, "resolvedSender"), "{id}");
            assert_eq!(verified.payer(), field::<Address>(row, "resolvedPayer"), "{id}");
            assert_eq!(tx.recover_signer().unwrap(), verified.sender(), "{id}");
            let expected_mode = match body.payer {
                Payer::SelfPay => PaymentMode::ImplicitSelf,
                Payer::Open => PaymentMode::Open,
                Payer::Named(payer) if payer.address() == verified.sender() => {
                    PaymentMode::ExplicitSelf
                }
                Payer::Named(_) => PaymentMode::Sponsored,
            };
            assert_eq!(verified.payment_mode(), expected_mode, "{id}");
            let payer_hash = (body.payer != Payer::SelfPay)
                .then(|| body.payer_signature_hash(verified.sender()));
            assert_eq!(payer_hash, field::<Option<B256>>(row, "payerSignatureHash"), "{id}");
            assert_eq!(
                body.replay_id(verified.sender()),
                field::<Option<B256>>(row, "replayId"),
                "{id}"
            );
            assert_eq!(tx.encode_2718_len(), raw.len(), "{id}");
            assert_eq!(
                decode_2718_canonical::<ProbeEnvelope>(&raw).unwrap().encoded_2718(),
                raw.as_ref(),
                "{id}"
            );
            let tagged = serde_json::to_value(ProbeEnvelope::Eip8430(tx.clone())).unwrap();
            assert_eq!(tagged["type"], "0x79");
            let unsigned: ProbeTyped = serde_json::from_value(tagged).unwrap();
            assert_eq!(unsigned, ProbeTyped::Eip8430(body.clone()), "{id}");
            assert_eq!(tx.kind(), TxKind::Call(Address::ZERO));
            assert_eq!(tx.gas_limit(), body.gas_limit);
            assert_eq!(tx.nonce(), body.nonce_sequence);
            let mut json = serde_json::to_value(&tx).unwrap();
            json["hash"] = json!(B256::ZERO);
            json["from"] = json!(Address::ZERO);
            json["to"] = Value::Null;
            json["input"] = json!("0x");
            json["value"] = json!("0x0");
            let rebuilt: SignedEip8430 = serde_json::from_value(json).unwrap();
            assert_eq!(rebuilt.encoded_2718(), raw.as_ref(), "{id}");
            assert_eq!(rebuilt.trie_hash(), tx.trie_hash(), "{id}");
            let single =
                SignedEip8430::try_from_signature(body.clone(), Signature::test_signature());
            if body.sender.is_none() && body.payer == Payer::SelfPay {
                assert!(single.is_ok(), "{id}");
                assert_eq!(
                    SignedEip8430::try_from_signature(
                        body,
                        Signature::from_raw(tx.sender_auth()).unwrap()
                    )
                    .unwrap(),
                    tx
                );
            } else {
                assert!(single.is_err(), "{id}");
            }
        }
    }
}

#[test]
fn p0_first_rejection_stage() {
    let fixtures = vectors();
    for row in fixtures["invalidTransactions"].as_array().unwrap() {
        let id = row["id"].as_str().unwrap();
        let raw: Bytes = field(row, "raw");
        let decoded = decode_2718_canonical::<SignedEip8430>(&raw);
        match row["mantleRejectAt"].as_str().unwrap() {
            "decode" => assert!(decoded.is_err(), "{id}"),
            "authorization" => {
                let tx = decoded.unwrap();
                assert!(tx.authorize().is_err(), "{id}");
                if id == "sender-high-s" {
                    assert!(tx.recover_signer().is_err());
                    assert!(tx.recover_signer_unchecked().is_ok());
                }
            }
            "consensus" => {
                let tx = decoded.unwrap();
                tx.authorize().unwrap();
                assert!(tx.body().validate_chain_and_nonce(1337).is_err(), "{id}");
            }
            stage => panic!("unknown failure stage {stage}"),
        }
    }
}

#[test]
fn p0_validity_windows() {
    let fixtures = vectors();
    for check in fixtures["timeChecks"].as_array().unwrap() {
        let row = ["transactions", "boundaryTransactions"]
            .into_iter()
            .flat_map(|group| fixtures[group].as_array().unwrap())
            .find(|row| row["id"] == check["transaction"])
            .unwrap();
        let body: TxEip8430 = field(row, "body");
        let now = field::<u64>(check, "blockTimestampSeconds") * 1000;
        assert_eq!(body.valid_at_ms(now), field::<bool>(check, "consensusTimeValid"), "{check}");
        assert_eq!(body.admissible_at_ms(now), field::<bool>(check, "poolTimeValid"), "{check}");
    }
}

#[test]
fn field_boundaries_and_nested_framing() {
    assert!(Payer::named(Address::ZERO).is_err());
    assert!(
        BoundedList::<Vec<op_alloy_consensus::transaction::eip8430::Call>, 1024>::try_from(
            vec![vec![]; 1025]
        )
        .is_err()
    );
    let mut body = vectors()["transactions"][0]["body"].clone();
    body["calls"] = json!(vec![Vec::<Value>::new(); 1024]);
    body["nonceKey"] = json!("0x10000000000000000");
    let wide: TxEip8430 = serde_json::from_value(body.clone()).unwrap();
    let tx = SignedEip8430::new(wide, Bytes::new(), Bytes::new());
    let raw = tx.encoded_2718();
    let combined = [raw.as_slice(), raw.as_slice()].concat();
    let mut cursor = combined.as_slice();
    let decoded = SignedEip8430::decode_2718(&mut cursor).unwrap();
    assert_eq!(decoded.body().nonce_key, U256::from(1) << 64);
    assert_eq!(cursor, raw.as_slice());
    body["calls"].as_array_mut().unwrap().push(json!([]));
    assert!(serde_json::from_value::<TxEip8430>(body).is_err());
}

#[test]
fn payer_fee_bounds() {
    let fixtures = vectors();
    for row in fixtures["settlements"].as_array().unwrap() {
        let body = TxEip8430 {
            gas_limit: field(row, "gasLimit"),
            max_fee_per_gas: u128::from(field::<u64>(row, "feeCap")),
            payer: Payer::Open,
            ..Default::default()
        };
        let limit = body.effective_gas_limit().unwrap();
        assert_eq!(body.payer.auth_cost(), field::<u64>(row, "payerAuthCost"));
        assert_eq!(limit, field::<u64>(&row["expected"], "effectiveGasLimit"));
        let operator = limit * field::<u64>(row, "operatorScalar") * 100 +
            field::<u64>(row, "operatorConstant");
        assert_eq!(
            body.max_payer_cost(U256::from(field::<u64>(row, "l1Fee")), U256::from(operator))
                .unwrap(),
            U256::from(field::<u64>(&row["expected"], "requiredBalance"))
        );
    }
    let mut body = TxEip8430 {
        gas_limit: u64::MAX - 5100,
        payer: Payer::Open,
        max_fee_per_gas: u128::MAX,
        ..Default::default()
    };
    assert_eq!(body.effective_gas_limit().unwrap(), u64::MAX);
    assert!(body.max_payer_cost(U256::ZERO, U256::MAX).is_err());
    body.gas_limit += 1;
    assert!(body.effective_gas_limit().is_err());
    body.payer = Payer::SelfPay;
    assert_eq!(body.effective_gas_limit().unwrap(), body.gas_limit);
}

#[test]
fn named_sender_is_recovered_in_both_signer_paths() {
    let fixtures = vectors();
    let row = fixtures["transactions"]
        .as_array()
        .unwrap()
        .iter()
        .find(|row| !row["body"]["sender"].is_null())
        .unwrap();
    let mut body: TxEip8430 = field(row, "body");
    body.sender = Some(Address::repeat_byte(0x55));
    let tx = SignedEip8430::new(body, field(row, "senderAuth"), field(row, "payerAuth"));
    assert_eq!(
        tx.authorize().unwrap_err(),
        op_alloy_consensus::transaction::eip8430::AuthorizationError::AddressMismatch
    );
    assert!(tx.recover_signer().is_err());
    assert!(tx.recover_signer_unchecked().is_err());
}

#[test]
fn invalid_signature_scalars_fail_both_recovery_paths() {
    let row = &vectors()["transactions"][0];
    let mut auth = field::<Bytes>(row, "senderAuth").to_vec();
    for field_range in [0..32, 32..64] {
        let original = auth.clone();
        for fill in [0, 255] {
            auth[field_range.clone()].fill(fill);
            let tx =
                SignedEip8430::new(field(row, "body"), Bytes::copy_from_slice(&auth), Bytes::new());
            assert!(tx.recover_signer().is_err());
            assert!(tx.recover_signer_unchecked().is_err());
        }
        auth = original;
    }
}
