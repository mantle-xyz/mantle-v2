package params

import "math/big"

// GetUpgradeConfigForMantle returns a fresh copy of the network defaults
// from mantle-xyz/op-geth v1.6.4. Custom networks use their own config.
func GetUpgradeConfigForMantle(chainID *big.Int) *ChainConfig {
	if chainID == nil || !chainID.IsUint64() {
		return nil
	}
	switch chainID.Uint64() {
	case 5000: // Mantle Mainnet
		return &ChainConfig{
			ChainID:                   new(big.Int).Set(chainID),
			BaseFeeTime:               u64Ptr(0),
			BVMETHMintUpgradeTime:     u64Ptr(0),
			MetaTxV2UpgradeTime:       u64Ptr(0),
			MetaTxV3UpgradeTime:       u64Ptr(1_742_367_600),
			ProxyOwnerUpgradeTime:     u64Ptr(1_742_367_600),
			MantleEverestTime:         u64Ptr(1_742_367_600),
			MantleSkadiTime:           u64Ptr(1_756_278_000),
			MantleLimbTime:            u64Ptr(1_768_374_000),
			MantleArsiaTime:           u64Ptr(1_776_841_200),
			MantleHoodiBvmUpgradeTime: nil,
			MantleElysiumTime:         nil,
		}
	case 5003: // Mantle Sepolia
		return &ChainConfig{
			ChainID:                   new(big.Int).Set(chainID),
			BaseFeeTime:               u64Ptr(1_704_891_600),
			BVMETHMintUpgradeTime:     u64Ptr(1_720_594_800),
			MetaTxV2UpgradeTime:       u64Ptr(1_720_594_800),
			MetaTxV3UpgradeTime:       u64Ptr(1_720_594_800),
			ProxyOwnerUpgradeTime:     nil,
			MantleEverestTime:         u64Ptr(1_737_010_800),
			MantleSkadiTime:           u64Ptr(1_752_649_200),
			MantleLimbTime:            u64Ptr(1_764_745_200),
			MantleArsiaTime:           u64Ptr(1_774_422_000),
			MantleHoodiBvmUpgradeTime: nil,
			MantleElysiumTime:         nil,
		}
	case 50002: // Mantle Hoodi
		return &ChainConfig{
			ChainID:                   new(big.Int).Set(chainID),
			BaseFeeTime:               u64Ptr(0),
			BVMETHMintUpgradeTime:     u64Ptr(0),
			MetaTxV2UpgradeTime:       u64Ptr(0),
			MetaTxV3UpgradeTime:       u64Ptr(0),
			ProxyOwnerUpgradeTime:     nil,
			MantleEverestTime:         u64Ptr(0),
			MantleSkadiTime:           u64Ptr(0),
			MantleLimbTime:            u64Ptr(0),
			MantleArsiaTime:           u64Ptr(0),
			MantleHoodiBvmUpgradeTime: u64Ptr(1_794_380_400),
			MantleElysiumTime:         nil,
		}
	default:
		return nil
	}
}

func u64Ptr(v uint64) *uint64 { return &v }
