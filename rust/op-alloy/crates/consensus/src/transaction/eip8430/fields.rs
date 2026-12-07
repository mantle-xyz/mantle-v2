//! Field types shared by the wire, signing and JSON representations.

use alloc::vec::Vec;
use alloy_primitives::{Address, Bytes, U256, bytes::BufMut};
use alloy_rlp::{Decodable, Encodable, Error, Header, RlpDecodable, RlpEncodable};

/// One call within a phase.
#[derive(Clone, Debug, PartialEq, Eq, Hash, RlpEncodable, RlpDecodable)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize))]
pub struct Call {
    /// Destination account.
    pub to: Address,
    /// Native value transferred by the call.
    pub value: U256,
    /// Calldata.
    pub data: Bytes,
}

/// A change applied before executing the call phases.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize), serde(tag = "type"))]
pub enum AccountChange {
    /// Sets or clears the sender's delegation.
    #[cfg_attr(feature = "serde", serde(rename = "0x1", alias = "0x01"))]
    Delegation {
        /// The zero address clears the delegation.
        target: Address,
    },
}

impl Encodable for AccountChange {
    fn encode(&self, out: &mut dyn BufMut) {
        let Self::Delegation { target } = self;
        Header { list: true, payload_length: 1 + target.length() }.encode(out);
        1u8.encode(out);
        target.encode(out);
    }
}

impl Decodable for AccountChange {
    fn decode(buf: &mut &[u8]) -> alloy_rlp::Result<Self> {
        let mut fields = Header::decode_bytes(buf, true)?;
        if u8::decode(&mut fields)? != 1 {
            return Err(Error::Custom("unsupported AA account change"));
        }
        let target = Address::decode(&mut fields)?;
        if !fields.is_empty() {
            return Err(Error::UnexpectedLength);
        }
        Ok(Self::Delegation { target })
    }
}

/// A list whose wire, Rust and JSON representations share the same item limit.
#[derive(Clone, Debug, PartialEq, Eq, Hash)]
#[cfg_attr(feature = "serde", derive(serde::Serialize), serde(transparent))]
pub struct BoundedList<T, const MAX: usize>(Vec<T>);

#[cfg(feature = "reth-core")]
impl<T, const MAX: usize> BoundedList<T, MAX> {
    pub(crate) const fn capacity(&self) -> usize {
        self.0.capacity()
    }
}

impl<T, const MAX: usize> Default for BoundedList<T, MAX> {
    fn default() -> Self {
        Self(Vec::new())
    }
}

impl<T, const MAX: usize> core::ops::Deref for BoundedList<T, MAX> {
    type Target = [T];

    fn deref(&self) -> &[T] {
        &self.0
    }
}

impl<T, const MAX: usize> TryFrom<Vec<T>> for BoundedList<T, MAX> {
    type Error = Error;

    fn try_from(items: Vec<T>) -> Result<Self, Error> {
        if items.len() > MAX {
            return Err(Error::Custom("AA list exceeds item limit"));
        }
        Ok(Self(items))
    }
}

impl<T: Encodable, const MAX: usize> Encodable for BoundedList<T, MAX> {
    fn encode(&self, out: &mut dyn BufMut) {
        self.0.encode(out);
    }

    fn length(&self) -> usize {
        self.0.length()
    }
}

impl<T: Decodable, const MAX: usize> Decodable for BoundedList<T, MAX> {
    fn decode(buf: &mut &[u8]) -> alloy_rlp::Result<Self> {
        let mut contents = Header::decode_bytes(buf, true)?;
        let mut items = Vec::new();
        while !contents.is_empty() {
            if items.len() == MAX {
                return Err(Error::Custom("AA list exceeds item limit"));
            }
            items.push(T::decode(&mut contents)?);
        }
        Ok(Self(items))
    }
}

#[cfg(feature = "serde")]
impl<'de, T: serde::Deserialize<'de>, const MAX: usize> serde::Deserialize<'de>
    for BoundedList<T, MAX>
{
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        struct ListVisitor<T, const N: usize>(core::marker::PhantomData<T>);
        impl<'de, T: serde::Deserialize<'de>, const N: usize> serde::de::Visitor<'de>
            for ListVisitor<T, N>
        {
            type Value = BoundedList<T, N>;

            fn expecting(&self, formatter: &mut core::fmt::Formatter<'_>) -> core::fmt::Result {
                write!(formatter, "a list of at most {N} items")
            }

            fn visit_seq<A: serde::de::SeqAccess<'de>>(
                self,
                mut seq: A,
            ) -> Result<Self::Value, A::Error> {
                let mut items = Vec::new();
                while items.len() < N {
                    let Some(item) = seq.next_element()? else { return Ok(BoundedList(items)) };
                    items.push(item);
                }
                if seq.next_element::<serde::de::IgnoredAny>()?.is_some() {
                    return Err(serde::de::Error::custom("AA list exceeds item limit"));
                }
                Ok(BoundedList(items))
            }
        }
        deserializer.deserialize_seq(ListVisitor::<T, MAX>(core::marker::PhantomData))
    }
}

/// Gas payer as committed to by both signers.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Hash)]
pub enum Payer {
    /// The sender pays without a second signature.
    #[default]
    SelfPay,
    /// Any signer can pay.
    Open,
    /// A specific nonzero address must authorize payment.
    Named(NamedPayer),
}

/// Address valid for the 20-byte payer encoding.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub struct NamedPayer(Address);

impl NamedPayer {
    /// Returns the address named on the wire.
    pub const fn address(self) -> Address {
        self.0
    }
}

impl Payer {
    /// Constructs a named payer, rejecting the reserved zero address.
    pub fn named(address: Address) -> alloy_rlp::Result<Self> {
        if address.is_zero() {
            return Err(Error::Custom("zero named AA payer"));
        }
        Ok(Self::Named(NamedPayer(address)))
    }

    fn wire(&self) -> &[u8] {
        match self {
            Self::SelfPay => &[],
            Self::Open => &[0],
            Self::Named(payer) => payer.0.as_slice(),
        }
    }

    fn from_wire(bytes: &[u8]) -> alloy_rlp::Result<Self> {
        match bytes {
            [] => Ok(Self::SelfPay),
            [0] => Ok(Self::Open),
            bytes if bytes.len() == 20 => Self::named(Address::from_slice(bytes)),
            _ => Err(Error::Custom("invalid AA payer")),
        }
    }
}

impl Encodable for Payer {
    fn encode(&self, out: &mut dyn BufMut) {
        self.wire().encode(out);
    }

    fn length(&self) -> usize {
        self.wire().length()
    }
}

impl Decodable for Payer {
    fn decode(buf: &mut &[u8]) -> alloy_rlp::Result<Self> {
        Self::from_wire(Header::decode_bytes(buf, false)?)
    }
}

#[cfg(feature = "serde")]
impl serde::Serialize for Payer {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        match self {
            Self::SelfPay => serializer.serialize_none(),
            Self::Open => serializer.serialize_str("0x00"),
            Self::Named(payer) => payer.0.serialize(serializer),
        }
    }
}

#[cfg(feature = "serde")]
impl<'de> serde::Deserialize<'de> for Payer {
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        match Option::<Bytes>::deserialize(deserializer)? {
            None => Ok(Self::SelfPay),
            Some(raw) if raw.is_empty() => {
                Err(serde::de::Error::custom("expected null for self-pay"))
            }
            Some(raw) => Self::from_wire(&raw).map_err(serde::de::Error::custom),
        }
    }
}
