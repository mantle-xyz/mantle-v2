use super::{AccountChange, BoundedList, Call, Payer, SignedEip8430, TxEip8430};
use alloc::vec::Vec;
use alloy_primitives::{Address, Bytes, Signature, U256};
use arbitrary::{Arbitrary, Result, Unstructured};

impl<'a> Arbitrary<'a> for Call {
    fn arbitrary(u: &mut Unstructured<'a>) -> Result<Self> {
        Ok(Self { to: u.arbitrary()?, value: u.arbitrary()?, data: u.arbitrary()? })
    }
}

impl<'a> Arbitrary<'a> for TxEip8430 {
    fn arbitrary(u: &mut Unstructured<'a>) -> Result<Self> {
        let payer = match u.int_in_range(0..=2u8)? {
            0 => Payer::SelfPay,
            1 => Payer::Open,
            _ => Payer::named(u.arbitrary()?).map_err(|_| arbitrary::Error::IncorrectFormat)?,
        };
        let change =
            u.arbitrary::<Option<Address>>()?.map(|target| AccountChange::Delegation { target });
        let nonce_key = if change.is_some() { U256::ZERO } else { u.arbitrary()? };
        let phases = u.arbitrary_iter::<Vec<Call>>()?.take(1024).collect::<Result<Vec<_>>>()?;
        Ok(Self {
            chain_id: u.arbitrary()?,
            sender: u.arbitrary()?,
            nonce_key,
            nonce_sequence: u.arbitrary()?,
            valid_after: u.arbitrary()?,
            valid_before: u.arbitrary()?,
            max_fee_per_gas: u.arbitrary()?,
            max_priority_fee_per_gas: u.arbitrary()?,
            gas_limit: u.arbitrary()?,
            calls: BoundedList::try_from(phases).expect("bounded iterator"),
            account_changes: BoundedList::try_from(change.into_iter().collect::<Vec<_>>())
                .expect("single change"),
            payer,
            metadata: u.arbitrary()?,
        })
    }
}

impl<'a> Arbitrary<'a> for SignedEip8430 {
    fn arbitrary(u: &mut Unstructured<'a>) -> Result<Self> {
        fn auth(u: &mut Unstructured<'_>, named: bool) -> Result<Bytes> {
            // Nonzero 128-bit scalars are always in range and low-s.
            let signature = Signature::new(
                U256::from(u.arbitrary::<u128>()?.max(1)),
                U256::from(u.arbitrary::<u128>()?.max(1)),
                u.arbitrary()?,
            );
            let mut bytes = Vec::with_capacity(if named { 85 } else { 65 });
            if named {
                bytes.extend_from_slice(Address::with_last_byte(1).as_slice());
            }
            bytes.extend_from_slice(&signature.as_bytes());
            Ok(bytes.into())
        }
        let body = TxEip8430::arbitrary(u)?;
        let sender = auth(u, body.sender.is_some())?;
        let payer = match body.payer {
            Payer::SelfPay => Bytes::new(),
            Payer::Open => auth(u, false)?,
            Payer::Named(_) => auth(u, true)?,
        };
        Ok(Self::new(body, sender, payer))
    }
}
