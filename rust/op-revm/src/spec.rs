//! Contains the `[OpSpecId]` type and its implementation.
use core::str::FromStr;
use revm::primitives::hardfork::{SpecId, UnknownHardfork, name as eth_name};

/// Optimism spec id.
#[repr(u8)]
#[derive(Clone, Copy, Debug, Hash, PartialEq, Eq, PartialOrd, Ord, Default)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize))]
#[allow(non_camel_case_types)]
pub enum OpSpecId {
    /// Bedrock spec id.
    BEDROCK = 100,
    /// Regolith spec id.
    REGOLITH,
    /// Canyon spec id.
    CANYON,
    /// Ecotone spec id.
    ECOTONE,
    /// Fjord spec id.
    FJORD,
    /// Granite spec id.
    GRANITE,
    /// Holocene spec id.
    HOLOCENE,
    /// Isthmus spec id.
    ISTHMUS,
    /// Jovian spec id.
    #[default]
    JOVIAN,
    /// Osaka spec id (Mantle Limb).
    OSAKA,
    /// Arsia spec id (Mantle). Mantle chains never activate Karst/Lagoon, so both are
    /// declared AFTER Arsia: `is_enabled_in` compares ordinals, and putting them before
    /// Arsia would make a Mantle-at-Arsia chain report Karst as enabled.
    ARSIA,
    /// [MANTLE] Native account abstraction on Mantle.
    MANTLE_EIP8430_UPGRADE,
    /// Karst spec id.
    KARST,
    /// Lagoon spec id.
    LAGOON,
}

impl OpSpecId {
    /// UPSTREAM-MIRROR(set): revm-primitives@43.0.0 `revm_primitives::hardfork::SpecId`
    ///
    /// Maps each OP fork onto the L1 fork whose semantics it activates. A new upstream
    /// `SpecId` needs a decision here: which OP fork (if any) turns it on.
    /// Converts the [`OpSpecId`] into a [`SpecId`].
    pub const fn into_eth_spec(self) -> SpecId {
        match self {
            Self::BEDROCK | Self::REGOLITH => SpecId::MERGE,
            Self::CANYON => SpecId::SHANGHAI,
            Self::ECOTONE | Self::FJORD | Self::GRANITE | Self::HOLOCENE => SpecId::CANCUN,
            Self::ISTHMUS | Self::JOVIAN => SpecId::PRAGUE,
            // Every Osaka-level fork maps to SpecId::OSAKA. Nothing maps to AMSTERDAM:
            // Mantle does not open any newly added eth/op hardfork.
            Self::OSAKA |
            Self::ARSIA |
            Self::MANTLE_EIP8430_UPGRADE |
            Self::KARST |
            Self::LAGOON => SpecId::OSAKA,
        }
    }

    /// The `CfgEnv::tx_gas_limit_cap` this spec needs, or `None` to keep revm's default.
    ///
    /// Mantle's `OSAKA` (Limb) and `ARSIA` map to [`SpecId::OSAKA`], which is what turns on
    /// EIP-7825's 16,777,216 gas cap -- a cap Mantle never activated and its traffic exceeds
    /// (mainnet block 100,437,956 carries a transaction asking for 54,000,000). Adopting
    /// EIP-7825 would take a hardfork, and this is the arm that would change.
    ///
    /// Matching on the variant rather than on `into_eth_spec().is_enabled_in(OSAKA)` is
    /// deliberate: `KARST` and `LAGOON` share that eth base but are OP's forks and do enforce
    /// the cap. Only Mantle chains resolve to `OSAKA`/`ARSIA`.
    pub const fn tx_gas_limit_cap_override(self) -> Option<u64> {
        match self {
            Self::OSAKA | Self::ARSIA | Self::MANTLE_EIP8430_UPGRADE => Some(u64::MAX),
            Self::BEDROCK |
            Self::REGOLITH |
            Self::CANYON |
            Self::ECOTONE |
            Self::FJORD |
            Self::GRANITE |
            Self::HOLOCENE |
            Self::ISTHMUS |
            Self::JOVIAN |
            Self::KARST |
            Self::LAGOON => None,
        }
    }

    /// [MANTLE] Whether this fork enables native EIP-8430 transactions and precompiles.
    /// Each new fork must explicitly choose whether it inherits native AA.
    pub const fn has_native_aa(self) -> bool {
        match self {
            Self::MANTLE_EIP8430_UPGRADE => true,
            Self::BEDROCK |
            Self::REGOLITH |
            Self::CANYON |
            Self::ECOTONE |
            Self::FJORD |
            Self::GRANITE |
            Self::HOLOCENE |
            Self::ISTHMUS |
            Self::JOVIAN |
            Self::OSAKA |
            Self::ARSIA |
            Self::KARST |
            Self::LAGOON => false,
        }
    }

    /// Checks if the [`OpSpecId`] is enabled in the other [`OpSpecId`].
    pub const fn is_enabled_in(self, other: Self) -> bool {
        other as u8 <= self as u8
    }
}

impl From<OpSpecId> for SpecId {
    fn from(spec: OpSpecId) -> Self {
        spec.into_eth_spec()
    }
}

impl FromStr for OpSpecId {
    type Err = UnknownHardfork;

    fn from_str(s: &str) -> Result<Self, Self::Err> {
        match s {
            name::BEDROCK => Ok(Self::BEDROCK),
            name::REGOLITH => Ok(Self::REGOLITH),
            name::CANYON => Ok(Self::CANYON),
            name::ECOTONE => Ok(Self::ECOTONE),
            name::FJORD => Ok(Self::FJORD),
            name::GRANITE => Ok(Self::GRANITE),
            name::HOLOCENE => Ok(Self::HOLOCENE),
            name::ISTHMUS => Ok(Self::ISTHMUS),
            name::JOVIAN => Ok(Self::JOVIAN),
            eth_name::OSAKA => Ok(Self::OSAKA),
            name::ARSIA => Ok(Self::ARSIA),
            name::MANTLE_EIP8430_UPGRADE => Ok(Self::MANTLE_EIP8430_UPGRADE),
            name::KARST => Ok(Self::KARST),
            name::LAGOON => Ok(Self::LAGOON),
            _ => Err(UnknownHardfork),
        }
    }
}

impl From<OpSpecId> for &'static str {
    fn from(spec_id: OpSpecId) -> Self {
        match spec_id {
            OpSpecId::BEDROCK => name::BEDROCK,
            OpSpecId::REGOLITH => name::REGOLITH,
            OpSpecId::CANYON => name::CANYON,
            OpSpecId::ECOTONE => name::ECOTONE,
            OpSpecId::FJORD => name::FJORD,
            OpSpecId::GRANITE => name::GRANITE,
            OpSpecId::HOLOCENE => name::HOLOCENE,
            OpSpecId::ISTHMUS => name::ISTHMUS,
            OpSpecId::JOVIAN => name::JOVIAN,
            OpSpecId::OSAKA => eth_name::OSAKA,
            OpSpecId::ARSIA => name::ARSIA,
            OpSpecId::MANTLE_EIP8430_UPGRADE => name::MANTLE_EIP8430_UPGRADE,
            OpSpecId::KARST => name::KARST,
            OpSpecId::LAGOON => name::LAGOON,
        }
    }
}

/// String identifiers for Optimism hardforks
pub mod name {
    /// Bedrock spec name.
    pub const BEDROCK: &str = "Bedrock";
    /// Regolith spec name.
    pub const REGOLITH: &str = "Regolith";
    /// Canyon spec name.
    pub const CANYON: &str = "Canyon";
    /// Ecotone spec name.
    pub const ECOTONE: &str = "Ecotone";
    /// Fjord spec name.
    pub const FJORD: &str = "Fjord";
    /// Granite spec name.
    pub const GRANITE: &str = "Granite";
    /// Holocene spec name.
    pub const HOLOCENE: &str = "Holocene";
    /// Isthmus spec name.
    pub const ISTHMUS: &str = "Isthmus";
    /// Jovian spec name.
    pub const JOVIAN: &str = "Jovian";
    /// Arsia spec name.
    pub const ARSIA: &str = "Arsia";
    /// Mantle native account abstraction spec name.
    pub const MANTLE_EIP8430_UPGRADE: &str = "MantleEIP8430Upgrade";
    /// Karst spec name.
    pub const KARST: &str = "Karst";
    /// Lagoon spec name.
    pub const LAGOON: &str = "Lagoon";
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::vec;

    #[test]
    fn test_op_spec_id_eth_spec_compatibility() {
        // Define test cases: (OpSpecId, enabled in ETH specs, enabled in OP specs)
        let test_cases = [
            (
                OpSpecId::BEDROCK,
                vec![
                    (SpecId::MERGE, true),
                    (SpecId::SHANGHAI, false),
                    (SpecId::CANCUN, false),
                    (SpecId::default(), false),
                ],
                vec![(OpSpecId::BEDROCK, true), (OpSpecId::REGOLITH, false)],
            ),
            (
                OpSpecId::REGOLITH,
                vec![
                    (SpecId::MERGE, true),
                    (SpecId::SHANGHAI, false),
                    (SpecId::CANCUN, false),
                    (SpecId::default(), false),
                ],
                vec![(OpSpecId::BEDROCK, true), (OpSpecId::REGOLITH, true)],
            ),
            (
                OpSpecId::CANYON,
                vec![
                    (SpecId::MERGE, true),
                    (SpecId::SHANGHAI, true),
                    (SpecId::CANCUN, false),
                    (SpecId::default(), false),
                ],
                vec![
                    (OpSpecId::BEDROCK, true),
                    (OpSpecId::REGOLITH, true),
                    (OpSpecId::CANYON, true),
                ],
            ),
            (
                OpSpecId::ECOTONE,
                vec![
                    (SpecId::MERGE, true),
                    (SpecId::SHANGHAI, true),
                    (SpecId::CANCUN, true),
                    (SpecId::default(), false),
                ],
                vec![
                    (OpSpecId::BEDROCK, true),
                    (OpSpecId::REGOLITH, true),
                    (OpSpecId::CANYON, true),
                    (OpSpecId::ECOTONE, true),
                ],
            ),
            (
                OpSpecId::FJORD,
                vec![
                    (SpecId::MERGE, true),
                    (SpecId::SHANGHAI, true),
                    (SpecId::CANCUN, true),
                    (SpecId::default(), false),
                ],
                vec![
                    (OpSpecId::BEDROCK, true),
                    (OpSpecId::REGOLITH, true),
                    (OpSpecId::CANYON, true),
                    (OpSpecId::ECOTONE, true),
                    (OpSpecId::FJORD, true),
                ],
            ),
            (
                OpSpecId::JOVIAN,
                vec![
                    (SpecId::PRAGUE, true),
                    (SpecId::SHANGHAI, true),
                    (SpecId::CANCUN, true),
                    (SpecId::MERGE, true),
                ],
                vec![
                    (OpSpecId::BEDROCK, true),
                    (OpSpecId::REGOLITH, true),
                    (OpSpecId::CANYON, true),
                    (OpSpecId::ECOTONE, true),
                    (OpSpecId::FJORD, true),
                    (OpSpecId::HOLOCENE, true),
                    (OpSpecId::ISTHMUS, true),
                    (OpSpecId::JOVIAN, true),
                ],
            ),
            (
                OpSpecId::KARST,
                vec![
                    (SpecId::OSAKA, true),
                    (SpecId::PRAGUE, true),
                    (SpecId::SHANGHAI, true),
                    (SpecId::CANCUN, true),
                    (SpecId::MERGE, true),
                ],
                vec![
                    (OpSpecId::BEDROCK, true),
                    (OpSpecId::REGOLITH, true),
                    (OpSpecId::CANYON, true),
                    (OpSpecId::ECOTONE, true),
                    (OpSpecId::FJORD, true),
                    (OpSpecId::HOLOCENE, true),
                    (OpSpecId::ISTHMUS, true),
                    (OpSpecId::JOVIAN, true),
                    (OpSpecId::KARST, true),
                ],
            ),
            (
                OpSpecId::ARSIA,
                vec![
                    (SpecId::PRAGUE, true),
                    (SpecId::SHANGHAI, true),
                    (SpecId::CANCUN, true),
                    (SpecId::MERGE, true),
                    (SpecId::OSAKA, true),
                ],
                vec![
                    (OpSpecId::BEDROCK, true),
                    (OpSpecId::REGOLITH, true),
                    (OpSpecId::CANYON, true),
                    (OpSpecId::ECOTONE, true),
                    (OpSpecId::FJORD, true),
                    (OpSpecId::HOLOCENE, true),
                    (OpSpecId::ISTHMUS, true),
                    (OpSpecId::OSAKA, true),
                ],
            ),
        ];

        for (op_spec, eth_tests, op_tests) in test_cases {
            // Test ETH spec compatibility
            for (eth_spec, expected) in eth_tests {
                assert_eq!(
                    op_spec.into_eth_spec().is_enabled_in(eth_spec),
                    expected,
                    "{:?} should {} be enabled in ETH {:?}",
                    op_spec,
                    if expected { "" } else { "not " },
                    eth_spec
                );
            }

            // Test OP spec compatibility
            for (other_op_spec, expected) in op_tests {
                assert_eq!(
                    op_spec.is_enabled_in(other_op_spec),
                    expected,
                    "{:?} should {} be enabled in OP {:?}",
                    op_spec,
                    if expected { "" } else { "not " },
                    other_op_spec
                );
            }
        }
    }

    #[test]
    fn default_op_spec_id() {
        assert_eq!(OpSpecId::default(), OpSpecId::JOVIAN);
    }

    #[test]
    fn karst_and_lagoon_eth_base_is_osaka() {
        // Lagoon (the hardfork that activates interop) is newer than Karst, so it must not
        // downgrade the eth base below Karst's OSAKA.
        assert_eq!(OpSpecId::KARST.into_eth_spec(), SpecId::OSAKA);
        assert_eq!(OpSpecId::LAGOON.into_eth_spec(), SpecId::OSAKA);
    }

    #[test]
    fn only_mantle_osaka_forks_override_the_tx_gas_limit_cap() {
        // All four share the eth base that turns EIP-7825 on, so an implementation reaching
        // for `into_eth_spec().is_enabled_in(OSAKA)` would exempt OP's two as well.
        for (spec, expected) in [
            (OpSpecId::OSAKA, Some(u64::MAX)),
            (OpSpecId::ARSIA, Some(u64::MAX)),
            (OpSpecId::MANTLE_EIP8430_UPGRADE, Some(u64::MAX)),
            (OpSpecId::KARST, None),
            (OpSpecId::LAGOON, None),
        ] {
            assert_eq!(spec.into_eth_spec(), SpecId::OSAKA, "{spec:?}");
            assert_eq!(spec.tx_gas_limit_cap_override(), expected, "{spec:?}");
        }
        // Mantle's third variant is pre-Osaka, where revm's default is already uncapped.
        assert_eq!(OpSpecId::ISTHMUS.tx_gas_limit_cap_override(), None);
    }

    /// Conformance guard: the eth base spec must be non-decreasing across the OP fork chronology
    /// (oldest to newest). A newer OP fork must never map to an older eth base.
    #[test]
    fn eth_base_is_monotonic_across_chronology() {
        // OP forks in chronological order, oldest first. LAGOON (the hardfork that activates
        // interop) is newest. This also matches the `OpSpecId` discriminant order, which
        // `is_enabled_in` relies on.
        let chronology = [
            OpSpecId::BEDROCK,
            OpSpecId::REGOLITH,
            OpSpecId::CANYON,
            OpSpecId::ECOTONE,
            OpSpecId::FJORD,
            OpSpecId::GRANITE,
            OpSpecId::HOLOCENE,
            OpSpecId::ISTHMUS,
            OpSpecId::JOVIAN,
            OpSpecId::KARST,
            OpSpecId::LAGOON,
        ];
        for pair in chronology.windows(2) {
            let [older, newer] = [pair[0], pair[1]];
            // The chronology must agree with the discriminant ordering.
            assert!(newer.is_enabled_in(older), "{newer:?} should be newer than {older:?}");
            assert!(
                newer.into_eth_spec() >= older.into_eth_spec(),
                "{newer:?} eth base {:?} is older than {older:?} eth base {:?}",
                newer.into_eth_spec(),
                older.into_eth_spec(),
            );
        }
    }
}
