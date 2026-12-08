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
            (
                "wrong-named-sender-prefix" |
                "named-sender-bare-auth" |
                "recovered-sender-prefixed-auth",
                "authorization",
            ) => assert_eq!(
                TxBaseStructure::validate(&decoded.unwrap()),
                Err(TxBaseStructuralError::MalformedSenderAuth)
            ),
            ("named-payer-bare-auth" | "open-payer-prefixed-auth", "authorization") => assert_eq!(
                TxBaseStructure::validate(&decoded.unwrap()),
                Err(TxBaseStructuralError::MalformedPayerAuth)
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

    // Retain the control's authentication modes while signing the edited wire payer.
    fn change_payer_encoding(
        &self,
        id: &str,
        wire_payer: &[u8],
        sender: &Account,
        payer: &Account,
    ) -> Value {
        let mut fields = self.fields.clone();
        fields[12] = encode(wire_payer);
        let sender_named = self.fields[1] != encode(Bytes::new());
        fields[13] = encode(sender.auth(signature_hash(0, &fields[..13]), sender_named));
        let mut payer_preimage = fields[..13].to_vec();
        payer_preimage[1] = encode(sender.address);
        let payer_named = self.fields[12] == encode(payer.address);
        fields[14] = encode(payer.auth(signature_hash(1, &payer_preimage), payer_named));
        self.case(id, "decode", Self::raw(&fields))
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
    let mut result = vec![
        plain.change_body(
            "two-delegations",
            "decode",
            9,
            list(&[change(1, target), change(1, Address::ZERO)]),
            alice,
        ),
        open.change_payer_encoding("zero-address-payer", Address::ZERO.as_slice(), alice, bob),
        open.change_payer_encoding("nonzero-one-byte-payer", &[1], alice, bob),
        plain.change_body(
            "chain-id-leading-zero",
            "decode",
            0,
            encode([0x00u8, 0x05, 0x39].as_slice()),
            alice,
        ),
        plain.change_body("1025-phases", "decode", 10, list(&vec![list(&[]); 1025]), alice),
        plain.case("trailing-byte", "decode", trailing),
        plain.change_body("chain-id-5000", "consensus", 0, encode(5000u64), alice),
        control("A7").change_body("sequence-saturated", "consensus", 3, encode(u64::MAX), alice),
        max.change_body("max-nonzero-sequence", "consensus", 3, encode(1u64), alice),
        max.change_body("max-no-expiry", "consensus", 5, encode(0u64), alice),
    ];
    for size in [19, 21] {
        let mut sender_bytes = alice.address.to_vec();
        let mut payer_bytes = bob.address.to_vec();
        sender_bytes.resize(size, 0);
        payer_bytes.resize(size, 0);
        result.push(named.change_body(
            &format!("sender-address-{size}"),
            "decode",
            1,
            encode(sender_bytes.as_slice()),
            alice,
        ));
        result.push(sponsor.change_payer_encoding(
            &format!("payer-address-{size}"),
            &payer_bytes,
            alice,
            bob,
        ));
    }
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
    let prefix = TxBaseConstants::K1_AUTHENTICATOR.as_slice();
    for (control, index, id) in
        [(&sponsor, 14, "named-payer-bare-auth"), (&named, 13, "named-sender-bare-auth")]
    {
        let auth = control.auth(index);
        result.push(control.change_auth(id, index, auth.strip_prefix(prefix).unwrap()));
    }
    for (control, index, id) in
        [(&open, 14, "open-payer-prefixed-auth"), (&plain, 13, "recovered-sender-prefixed-auth")]
    {
        let auth = [prefix, &control.auth(index)].concat();
        result.push(control.change_auth(id, index, &auth));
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
