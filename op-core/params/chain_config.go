// Package params holds the L2 chain parameters used by Mantle services.
package params

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/params"
)

// OptimismConfig is serialized in rollup.Config as chain_op_config.
type OptimismConfig struct {
	EIP1559Elasticity        uint64  `json:"eip1559Elasticity"`
	EIP1559Denominator       uint64  `json:"eip1559Denominator"`
	EIP1559DenominatorCanyon *uint64 `json:"eip1559DenominatorCanyon,omitempty"`
}

func (*OptimismConfig) String() string { return "optimism" }

// ChainConfig is the subset of the execution-layer chain config needed by
// Mantle services. Its JSON keys match debug_chainConfig and genesis.config.
// A nil timestamp disables a fork. A zero timestamp activates it at genesis.
type ChainConfig struct {
	ChainID *big.Int `json:"chainId"`

	// Registry-backed devnets include the pre-Bedrock Ethereum schedule.
	HomesteadBlock      *big.Int `json:"homesteadBlock,omitempty"`
	EIP150Block         *big.Int `json:"eip150Block,omitempty"`
	EIP155Block         *big.Int `json:"eip155Block,omitempty"`
	EIP158Block         *big.Int `json:"eip158Block,omitempty"`
	ByzantiumBlock      *big.Int `json:"byzantiumBlock,omitempty"`
	ConstantinopleBlock *big.Int `json:"constantinopleBlock,omitempty"`
	PetersburgBlock     *big.Int `json:"petersburgBlock,omitempty"`
	IstanbulBlock       *big.Int `json:"istanbulBlock,omitempty"`
	MuirGlacierBlock    *big.Int `json:"muirGlacierBlock,omitempty"`
	BerlinBlock         *big.Int `json:"berlinBlock,omitempty"`
	LondonBlock         *big.Int `json:"londonBlock,omitempty"`
	ArrowGlacierBlock   *big.Int `json:"arrowGlacierBlock,omitempty"`
	GrayGlacierBlock    *big.Int `json:"grayGlacierBlock,omitempty"`
	MergeNetsplitBlock  *big.Int `json:"mergeNetsplitBlock,omitempty"`

	ShanghaiTime  *uint64 `json:"shanghaiTime,omitempty"`
	CancunTime    *uint64 `json:"cancunTime,omitempty"`
	PragueTime    *uint64 `json:"pragueTime,omitempty"`
	OsakaTime     *uint64 `json:"osakaTime,omitempty"`
	AmsterdamTime *uint64 `json:"amsterdamTime,omitempty"`

	BedrockBlock *big.Int `json:"bedrockBlock,omitempty"`
	RegolithTime *uint64  `json:"regolithTime,omitempty"`
	CanyonTime   *uint64  `json:"canyonTime,omitempty"`
	EcotoneTime  *uint64  `json:"ecotoneTime,omitempty"`
	FjordTime    *uint64  `json:"fjordTime,omitempty"`
	GraniteTime  *uint64  `json:"graniteTime,omitempty"`
	HoloceneTime *uint64  `json:"holoceneTime,omitempty"`
	IsthmusTime  *uint64  `json:"isthmusTime,omitempty"`
	JovianTime   *uint64  `json:"jovianTime,omitempty"`
	InteropTime  *uint64  `json:"interopTime,omitempty"`

	BaseFeeTime               *uint64 `json:"baseFeeTime,omitempty"`
	BVMETHMintUpgradeTime     *uint64 `json:"bvmETHMintUpgradeTime,omitempty"`
	MetaTxV2UpgradeTime       *uint64 `json:"metaTxV2UpgradeTime,omitempty"`
	MetaTxV3UpgradeTime       *uint64 `json:"metaTxV3UpgradeTime,omitempty"`
	ProxyOwnerUpgradeTime     *uint64 `json:"proxyOwnerUpgradeTime,omitempty"`
	MantleEverestTime         *uint64 `json:"mantleEverestTime,omitempty"`
	MantleSkadiTime           *uint64 `json:"mantleSkadiTime,omitempty"`
	MantleLimbTime            *uint64 `json:"mantleLimbTime,omitempty"`
	MantleArsiaTime           *uint64 `json:"mantleArsiaTime,omitempty"`
	MantleElysiumTime         *uint64 `json:"mantleElysiumTime,omitempty"`
	MantleHoodiBvmUpgradeTime *uint64 `json:"mantleHoodiBvmUpgradeTime,omitempty"`

	TerminalTotalDifficulty *big.Int        `json:"terminalTotalDifficulty,omitempty"`
	DepositContractAddress  *common.Address `json:"depositContractAddress,omitempty"`
	Optimism                *OptimismConfig `json:"optimism,omitempty"`
}

func (c *ChainConfig) IsCanyon(timestamp uint64) bool {
	return c.CanyonTime != nil && timestamp >= *c.CanyonTime
}

func (c *ChainConfig) IsIsthmus(timestamp uint64) bool {
	return c.IsthmusTime != nil && timestamp >= *c.IsthmusTime
}

func (c *ChainConfig) IsMantleSkadi(timestamp uint64) bool {
	return c.MantleSkadiTime != nil && timestamp >= *c.MantleSkadiTime
}

func (c *ChainConfig) IsEcotone(timestamp uint64) bool {
	return c.EcotoneTime != nil && timestamp >= *c.EcotoneTime
}

func (c *ChainConfig) IsHolocene(timestamp uint64) bool {
	return c.HoloceneTime != nil && timestamp >= *c.HoloceneTime
}

func (c *ChainConfig) IsJovian(timestamp uint64) bool {
	return c.JovianTime != nil && timestamp >= *c.JovianTime
}

func (c *ChainConfig) IsMantleArsia(timestamp uint64) bool {
	return c.MantleArsiaTime != nil && timestamp >= *c.MantleArsiaTime
}

// GethChainConfig projects the Ethereum fork schedule selected by the
// genesis builder. Mantle maps Prague to Skadi, independently of Isthmus.
func (c *ChainConfig) GethChainConfig() *params.ChainConfig {
	out := &params.ChainConfig{
		ChainID:                 c.ChainID,
		HomesteadBlock:          c.HomesteadBlock,
		EIP150Block:             c.EIP150Block,
		EIP155Block:             c.EIP155Block,
		EIP158Block:             c.EIP158Block,
		ByzantiumBlock:          c.ByzantiumBlock,
		ConstantinopleBlock:     c.ConstantinopleBlock,
		PetersburgBlock:         c.PetersburgBlock,
		IstanbulBlock:           c.IstanbulBlock,
		MuirGlacierBlock:        c.MuirGlacierBlock,
		BerlinBlock:             c.BerlinBlock,
		LondonBlock:             c.LondonBlock,
		ArrowGlacierBlock:       c.ArrowGlacierBlock,
		GrayGlacierBlock:        c.GrayGlacierBlock,
		MergeNetsplitBlock:      c.MergeNetsplitBlock,
		TerminalTotalDifficulty: c.TerminalTotalDifficulty,
		ShanghaiTime:            c.ShanghaiTime,
		CancunTime:              c.CancunTime,
		PragueTime:              c.PragueTime,
		OsakaTime:               c.OsakaTime,
		AmsterdamTime:           c.AmsterdamTime,
	}
	if c.DepositContractAddress != nil {
		out.DepositContractAddress = *c.DepositContractAddress
	}
	return out
}
