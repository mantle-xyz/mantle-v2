//! Build each wire fixture from a signed, valid control. Re-sign after body edits.
use super::*;
use alloy_rlp::{Header, PayloadView, encode};
use base_common_consensus::TxBaseStructuralError;
use k256::elliptic_curve::{Curve, bigint::Encoding};

fn list(fields: &[Vec<u8>]) -> Vec<u8> {
    let mut out = Vec::new();
    Header { list: true, payload_length: fields.iter().map(Vec::len).sum() }.encode(&mut out);
    for field in fields {
        out.extend_from_slice(field);
    }
    out
}

fn signature_hash(domain: u8, fields: &[Vec<u8>]) -> B256 {
    let mut preimage = vec![0x79, domain];
    preimage.extend(list(fields));
    keccak256(preimage)
}

struct Control<'a> {
    id: &'a str,
    fields: Vec<Vec<u8>>,
}

impl Control<'_> {
    fn raw(fields: &[Vec<u8>]) -> Vec<u8> {
        let mut raw = vec![0x79];
        raw.extend(list(fields));
        raw
    }

    fn case(&self, id: &str, stage: &str, raw: Vec<u8>) -> Value {
        let decoded = decode_2718_canonical::<TxBaseSigned>(&raw);
        match (id, stage) {
            ("two-delegations", _) => assert_eq!(
                TxBaseStructure::validate(&decoded.unwrap()),
                Err(TxBaseStructuralError::MalformedAccountChange)
            ),
            (_, "decode") => assert!(decoded.is_err(), "{id}"),
            (_, "consensus") => TxBaseStructure::validate(&decoded.unwrap()).unwrap(),
            ("wrong-named-sender-prefix", _) => assert_eq!(
                TxBaseStructure::validate(&decoded.unwrap()),
                Err(TxBaseStructuralError::MalformedSenderAuth)
            ),
            (_, "authorization") => assert!(decoded.is_ok(), "{id}"),
            _ => unreachable!(),
        }
        json!({"id": id, "source": self.id, "mantleRejectAt": stage, "raw": Bytes::from(raw)})
    }

    fn change_body(
        &self,
        id: &str,
        stage: &str,
        index: usize,
        field: Vec<u8>,
        alice: &Account,
    ) -> Value {
        // These controls are all implicitly self-paid.
        let mut fields = self.fields.clone();
        assert_eq!(fields[14], encode(Bytes::new()));
        fields[index] = field;
        let hash = signature_hash(0, &fields[..13]);
        fields[13] = encode(alice.auth(hash, fields[1] != encode(Bytes::new())));
        self.case(id, stage, Self::raw(&fields))
    }

    fn auth(&self, index: usize) -> Vec<u8> {
        Header::decode_bytes(&mut self.fields[index].as_slice(), false).unwrap().to_vec()
    }

    fn change_auth(&self, id: &str, index: usize, auth: &[u8]) -> Value {
        let mut fields = self.fields.clone();
        fields[index] = encode(auth);
        self.case(id, "authorization", Self::raw(&fields))
    }
}

pub(super) fn cases(
    matrix: &[Value],
    controls: &[Value],
    alice: &Account,
    bob: &Account,
    carol: &Account,
) -> Vec<Value> {
    let control = |id| {
        let source = matrix.iter().chain(controls).find(|v| v["id"] == id).unwrap();
        let raw: Bytes = source["raw"].as_str().unwrap().parse().unwrap();
        let PayloadView::List(fields) = Header::decode_raw(&mut &raw[1..]).unwrap() else {
            unreachable!()
        };
        Control { id, fields: fields.into_iter().map(<[u8]>::to_vec).collect() }
    };
    let plain = control("ordinary-seconds");
    let named = control("ordinary-named");
    let open = control("B7");
    let sponsor = control("D7");
    let max = control("AM");
    let change = |tag: u8, target| list(&[encode(tag), encode(target)]);
    let target = Address::repeat_byte(0x55);
    let mut trailing = Control::raw(&plain.fields);
    trailing.push(0);
    // Encode the open-payer sentinel at the wrong width. Both parties still
    // authorize these exact body bytes in their respective domains.
    let mut zero_payer = open.fields.clone();
    zero_payer[12] = encode(Address::ZERO);
    zero_payer[13] = encode(alice.auth(signature_hash(0, &zero_payer[..13]), false));
    let mut payer_preimage = zero_payer[..13].to_vec();
    payer_preimage[1] = encode(alice.address);
    zero_payer[14] = encode(bob.auth(signature_hash(1, &payer_preimage), false));
    let mut result = vec![
        plain.change_body(
            "two-delegations",
            "decode",
            9,
            list(&[change(1, target), change(1, Address::ZERO)]),
            alice,
        ),
        open.case("zero-address-payer", "decode", Control::raw(&zero_payer)),
        plain.change_body("1025-phases", "decode", 10, list(&vec![list(&[]); 1025]), alice),
        plain.case("trailing-byte", "decode", trailing),
        plain.change_body("chain-id-5000", "consensus", 0, encode(5000u64), alice),
        max.change_body("max-nonzero-sequence", "consensus", 3, encode(1u64), alice),
        max.change_body("max-no-expiry", "consensus", 5, encode(0u64), alice),
    ];
    for tag in [2, 3] {
        result.push(plain.change_body(
            &format!("delegation-type-{tag}"),
            "decode",
            9,
            list(&[change(tag, target)]),
            alice,
        ));
    }
    let mut delegation = control("A7").change_body(
        "lane-with-delegation",
        "consensus",
        9,
        list(&[change(1, target)]),
        alice,
    );
    delegation["simulationError"] = json!("invalidParams");
    result.push(delegation);

    let payer_hash = |c: &Control<'_>| {
        let mut body = c.fields[..13].to_vec();
        body[1] = encode(alice.address);
        signature_hash(1, &body)
    };
    result.push(plain.change_auth(
        "implicit-with-payer-auth",
        14,
        &alice.auth(payer_hash(&plain), false),
    ));
    for (c, index, role) in [(&named, 13, "sender"), (&sponsor, 14, "payer")] {
        let mut auth = c.auth(index);
        auth[19] = 2;
        result.push(c.change_auth(&format!("wrong-named-{role}-prefix"), index, &auth));
    }
    for (c, index, role) in [
        (&plain, 13, "sender"),
        (&named, 13, "sender"),
        (&open, 14, "payer"),
        (&sponsor, 14, "payer"),
    ] {
        let mut auth = c.auth(index);
        let size = auth.len();
        result.push(c.change_auth(
            &format!("{role}-length-{}", size - 1),
            index,
            &auth[..size - 1],
        ));
        auth.push(0);
        result.push(c.change_auth(&format!("{role}-length-{}", size + 1), index, &auth));
    }
    for (c, index, role) in [(&plain, 13, "sender"), (&sponsor, 14, "payer")] {
        let mut auth = c.auth(index);
        let n = auth.len();
        auth[n - 1] -= 27;
        result.push(c.change_auth(&format!("{role}-noncanonical-v"), index, &auth));
        let mut auth = c.auth(index);
        let order = U256::from_be_slice(&k256::Secp256k1::ORDER.to_be_bytes());
        let high_s = order - U256::from_be_slice(&auth[n - 33..n - 1]);
        auth[n - 33..n - 1].copy_from_slice(&high_s.to_be_bytes::<32>());
        auth[n - 1] = 55 - auth[n - 1];
        result.push(c.change_auth(&format!("{role}-high-s"), index, &auth));
    }
    result.push(sponsor.change_auth(
        "named-payer-mismatch",
        14,
        &carol.auth(payer_hash(&sponsor), true),
    ));
    // D7 has a named sender, so only the domain byte differs between preimages.
    result.push(sponsor.change_auth(
        "payer-wrong-domain",
        14,
        &bob.auth(signature_hash(0, &sponsor.fields[..13]), true),
    ));
    result
}
