//! Acceptance tests against the P0 vectors produced by the pinned Base reference.
#![cfg(all(feature = "k256", feature = "serde"))]

use alloy_consensus::{Transaction, transaction::SignerRecoverable};
use alloy_eips::{Decodable2718, Encodable2718};
use alloy_primitives::{Address, B256, Bytes, Signature, TxKind, U256};
use op_alloy_consensus::{
    OpPooledTransaction, OpReceiptEnvelope, OpTxEnvelope, OpTypedTransaction,
    decode_2718_canonical,
    transaction::eip8430::{
        AccountChange, AuthorizationError, BoundedList, IntrinsicGas, NonceMode, Payer,
        PaymentMode, PoolFeeError, ProtocolError, SignedEip8430, TxEip8430,
    },
};
use serde::de::DeserializeOwned;
use serde_json::{Value, json};

fn vectors() -> Value {
    serde_json::from_str(include_str!("../../../testdata/eip8430/v1.json")).unwrap()
}

fn field<T: DeserializeOwned>(row: &Value, key: &str) -> T {
    serde_json::from_value(row[key].clone()).unwrap()
}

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
            assert_eq!(tx.resolved_payer(verified.sender()).unwrap(), verified.payer(), "{id}");
            assert_eq!(tx.recover_signer().unwrap(), verified.sender(), "{id}");
            let expected_nonce = match body.nonce_key {
                U256::ZERO => NonceMode::Account,
                U256::MAX => NonceMode::NonceFree,
                lane => NonceMode::Lane(lane),
            };
            assert_eq!(body.validate_chain_and_nonce(1337), Ok(expected_nonce), "{id}");
            let gas = &row["gas"];
            assert_eq!(
                body.validate_gas_limit(verified.sender()).unwrap(),
                IntrinsicGas {
                    base: field(gas, "base"),
                    sender_auth: field(gas, "senderAuth"),
                    payer_auth: field(gas, "payerAuth"),
                    first_call: field(gas, "firstCall"),
                    sender_account: field(gas, "senderAccount"),
                    value_transfer: field(gas, "valueTransfer"),
                    nonce_key: field(gas, "nonceKey"),
                    account_changes: field(gas, "accountChanges"),
                    payload: field(gas, "payload"),
                    payload_floor: field(gas, "payloadFloor"),
                    sender_intrinsic: field(gas, "senderIntrinsic"),
                    sender_floor: field(gas, "senderFloor"),
                },
                "{id}"
            );
            assert_eq!(
                body.effective_gas_limit().unwrap(),
                field::<u64>(gas, "effectiveGasLimit"),
                "{id}"
            );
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
            let envelope = decode_2718_canonical::<OpTxEnvelope>(&raw).unwrap();
            assert_eq!(envelope.encoded_2718(), raw.as_ref(), "{id}");
            assert_eq!(envelope.tx_hash(), tx.trie_hash(), "{id}");
            assert_eq!(envelope.recover_signer().unwrap(), verified.sender(), "{id}");
            let pooled = envelope.clone().try_into_pooled().unwrap();
            assert_eq!(pooled.encoded_2718(), raw.as_ref(), "{id}");
            assert_eq!(*pooled.hash(), envelope.tx_hash(), "{id}");
            assert!(pooled.signature().is_none());
            let frame = alloy_rlp::encode(&pooled);
            let received: OpPooledTransaction = alloy_rlp::decode_exact(&frame).unwrap();
            assert_eq!(received.into_op_envelope(), envelope, "{id}");
            assert!(pooled.try_into_eth_envelope().is_err());
            assert!(envelope.clone().try_into_eth_pooled().is_err());
            assert!(envelope.clone().try_into_eth_envelope().is_err());
            let tagged = serde_json::to_value(&envelope).unwrap();
            assert_eq!(tagged["type"], "0x79");
            assert_eq!(serde_json::from_value::<OpTxEnvelope>(tagged.clone()).unwrap(), envelope);
            let unsigned: OpTypedTransaction = serde_json::from_value(tagged).unwrap();
            assert_eq!(unsigned, OpTypedTransaction::Eip8430(body.clone()), "{id}");
            let single_ok = body.sender.is_none() && body.payer == Payer::SelfPay;
            assert_eq!(
                OpTxEnvelope::new_unhashed(unsigned.clone(), Signature::test_signature()).is_ok(),
                single_ok
            );
            assert_eq!(
                OpTxEnvelope::new_unchecked(unsigned, Signature::test_signature(), tx.trie_hash())
                    .is_ok(),
                single_ok
            );
            #[cfg(feature = "reth-codec")]
            {
                use reth_codecs::Compact;
                let mut buf = Vec::new();
                let n = envelope.to_compact(&mut buf);
                let (decoded, rest) = OpTxEnvelope::from_compact(&buf, n);
                assert!(rest.is_empty());
                assert_eq!(decoded.encoded_2718(), raw.as_ref(), "{id}");
            }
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
            "decode" => {
                use alloy_rlp::Error::{Custom, LeadingZero, UnexpectedLength};
                let error = match id {
                    "two-delegations" | "1025-phases" => Custom("AA list exceeds item limit"),
                    "zero-address-payer" => Custom("zero named AA payer"),
                    "nonzero-one-byte-payer" | "payer-address-19" | "payer-address-21" => {
                        Custom("invalid AA payer")
                    }
                    "sender-address-19" | "sender-address-21" => Custom("invalid AA sender"),
                    "chain-id-leading-zero" => LeadingZero,
                    "delegation-type-2" | "delegation-type-3" => {
                        Custom("unsupported AA account change")
                    }
                    "trailing-byte" => UnexpectedLength,
                    _ => panic!("unclassified decode case {id}"),
                };
                let alloy_eips::eip2718::Eip2718Error::RlpError(actual) = decoded.unwrap_err()
                else {
                    panic!("{id}: expected an RLP decoding error");
                };
                assert_eq!(actual, error, "{id}");
            }
            "authorization" => {
                let tx = decoded.unwrap();
                let error = match id {
                    "named-payer-mismatch" | "payer-wrong-domain" => {
                        AuthorizationError::AddressMismatch
                    }
                    "sender-high-s" |
                    "payer-high-s" |
                    "sender-noncanonical-v" |
                    "payer-noncanonical-v" => AuthorizationError::Signature,
                    "implicit-with-payer-auth" |
                    "wrong-named-sender-prefix" |
                    "wrong-named-payer-prefix" |
                    "named-payer-bare-auth" |
                    "named-sender-bare-auth" |
                    "open-payer-prefixed-auth" |
                    "recovered-sender-prefixed-auth" |
                    "sender-length-64" |
                    "sender-length-66" |
                    "sender-length-84" |
                    "sender-length-86" |
                    "payer-length-64" |
                    "payer-length-66" |
                    "payer-length-84" |
                    "payer-length-86" => AuthorizationError::Format,
                    _ => panic!("unclassified authorization case {id}"),
                };
                assert_eq!(tx.authorize().unwrap_err(), error, "{id}");
                if id == "sender-high-s" {
                    assert!(tx.recover_signer().is_err());
                    assert_eq!(
                        tx.recover_signer_unchecked().unwrap(),
                        field::<Address>(&fixtures["accounts"], "alice")
                    );
                }
            }
            "consensus" => {
                let tx = decoded.unwrap();
                tx.authorize().unwrap();
                let error = match id {
                    "sequence-saturated" => ProtocolError::SequenceSaturated,
                    "chain-id-5000" => ProtocolError::ChainId,
                    "max-nonzero-sequence" => ProtocolError::NonceFreeSequence,
                    "max-no-expiry" => ProtocolError::MissingExpiry,
                    "lane-with-delegation" => ProtocolError::DelegationNonce,
                    _ => panic!("unclassified consensus case {id}"),
                };
                assert_eq!(tx.body().validate_chain_and_nonce(1337), Err(error), "{id}");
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

#[test]
fn signed_fee_caps_at_block_and_pool_boundaries() {
    let key = alloy_signer::k256::ecdsa::SigningKey::from_slice(B256::with_last_byte(1).as_slice())
        .unwrap();
    let sender = Address::from_private_key(&key);
    let signed = |tip, cap| {
        let tx = TxEip8430 {
            chain_id: 1337,
            gas_limit: 100_000,
            max_priority_fee_per_gas: tip,
            max_fee_per_gas: cap,
            ..Default::default()
        };
        let sig = key.sign_prehash_recoverable(tx.sender_signature_hash().as_slice()).unwrap();
        let signed = SignedEip8430::try_from_signature(tx, sig.into()).unwrap();
        assert_eq!(signed.authorize().unwrap().sender(), sender);
        signed
    };
    let zero = signed(0, 0);
    assert!(zero.body().validate_gas_limit(sender).is_ok());
    assert_eq!(zero.body().validate_block_fees(0), Ok(()));
    assert_eq!(zero.body().validate_block_fees(1), Err(ProtocolError::FeeCapBelowBaseFee));
    assert_eq!(zero.body().validate_pool_fees(), Err(PoolFeeError::ZeroMaxFee));

    let above = signed(2, 1);
    assert_eq!(above.body().validate_block_fees(0), Err(ProtocolError::TipAboveFeeCap));
    assert_eq!(
        above.body().validate_pool_fees(),
        Err(PoolFeeError::Protocol(ProtocolError::TipAboveFeeCap))
    );
    let equal = signed(2, 2);
    assert_eq!(equal.body().validate_block_fees(2), Ok(()));
    assert_eq!(equal.body().validate_pool_fees(), Ok(()));
}

#[test]
fn sender_budget_must_cover_intrinsic_and_floor() {
    let fixtures = vectors();
    for id in ["A0", "A7"] {
        let row = fixtures["transactions"]
            .as_array()
            .unwrap()
            .iter()
            .find(|row| row["id"] == id)
            .unwrap();
        let mut body: TxEip8430 = field(row, "body");
        let sender = field(row, "resolvedSender");
        let intrinsic = field::<u64>(&row["gas"], "senderIntrinsic");
        let floor = field::<u64>(&row["gas"], "senderFloor");
        assert_eq!(floor > intrinsic, id == "A0");
        let required = intrinsic.max(floor);
        body.gas_limit = required - 1;
        assert_eq!(
            body.validate_gas_limit(sender),
            Err(ProtocolError::InsufficientGas { available: required - 1, required })
        );
        body.gas_limit = required;
        assert!(body.validate_gas_limit(sender).is_ok());
    }
}

#[test]
fn delegation_json_accepts_padded_tag_and_emits_canonical_tag() {
    let target = Address::repeat_byte(0x55);
    let change: AccountChange =
        serde_json::from_value(json!({"type":"0x01","target":target})).unwrap();
    assert_eq!(change, AccountChange::Delegation { target });
    assert_eq!(serde_json::to_value(change).unwrap(), json!({"type":"0x1","target":target}));
}

#[test]
fn p0_receipt_encodings() {
    let fixtures = vectors();
    for row in fixtures["receipts"].as_array().unwrap() {
        let raw: Bytes = field(row, "raw");
        let envelope = OpReceiptEnvelope::decode_2718_exact(&raw).unwrap();
        assert_eq!(envelope.encoded_2718(), raw.as_ref());
        let OpReceiptEnvelope::Eip8430(eip8430) = &envelope else { panic!("expected AA receipt") };
        assert_eq!(eip8430.receipt.committed_phases, field::<u64>(row, "committedPhases"));
        assert_eq!(eip8430.logs_bloom, field::<alloy_primitives::Bloom>(row, "logsBloom"));
        assert_eq!(eip8430.receipt.inner.logs, field::<Vec<alloy_primitives::Log>>(row, "logs"));
        assert_eq!(
            eip8430.receipt.inner.cumulative_gas_used,
            field::<u64>(row, "cumulativeGasUsed")
        );
        assert_eq!(eip8430.receipt.inner.status.coerce_status(), field::<bool>(row, "status"));
        let body: TxEip8430 = field(
            fixtures["transactions"]
                .as_array()
                .unwrap()
                .iter()
                .find(|v| v["id"] == row["transaction"])
                .unwrap(),
            "body",
        );
        eip8430.receipt.validate_committed_phases(body.calls.len()).unwrap();
        assert_eq!(eip8430.receipt.inner.bloom_slow(), eip8430.logs_bloom);
        #[cfg(feature = "reth-codec")]
        {
            use reth_codecs::{Compress, Decompress};
            let receipt = op_alloy_consensus::OpReceipt::Eip8430(eip8430.receipt.clone());
            assert_eq!(
                op_alloy_consensus::OpReceipt::decompress(&receipt.clone().compress()).unwrap(),
                receipt
            );
        }
    }
}

#[test]
fn p0_nonce_manager_storage_layout() {
    use op_alloy_consensus::transaction::eip8430::nonce_manager::*;
    let v = &vectors()["nonceManager"];
    assert_eq!(ADDRESS, field::<Address>(v, "address"));
    assert_eq!(RING_CAPACITY, field::<u64>(v, "capacity"));
    for (slot, key) in [
        (LANE_ROOT, "laneRoot"),
        (SEEN_ROOT, "seenRoot"),
        (RING_ROOT, "ringRoot"),
        (POINTER_SLOT, "pointerSlot"),
    ] {
        assert_eq!(slot, field::<B256>(v, key));
    }
    let lane = &v["lane"];
    let sender = field(lane, "sender");
    assert_eq!(nonce_slot(sender, field(lane, "key")), field::<B256>(lane, "slot"));
    let wide = U256::from(1) << 64;
    assert_ne!(nonce_slot(sender, wide), nonce_slot(sender, U256::ZERO));
    assert_eq!(seen_slot(field(&v["seen"], "replayId")), field::<B256>(&v["seen"], "slot"));
    assert_eq!(ring_slot(field(&v["ring"], "index")), field::<B256>(&v["ring"], "slot"));
}
