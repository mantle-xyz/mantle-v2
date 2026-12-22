package superchain

import (
	"math/big"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
)

// OpChainConfig maps a registry entry to execution parameters using the
// fork mapping from mantle-xyz/op-geth v1.6.4. Mantle networks load their
// own schedules from rollup.json and op-core/params.
func (c *ChainConfig) OpChainConfig() *opparams.ChainConfig {
	forks := c.Hardforks
	cfg := &opparams.ChainConfig{
		ChainID:                 new(big.Int).SetUint64(c.ChainID),
		HomesteadBlock:          new(big.Int),
		EIP150Block:             new(big.Int),
		EIP155Block:             new(big.Int),
		EIP158Block:             new(big.Int),
		ByzantiumBlock:          new(big.Int),
		ConstantinopleBlock:     new(big.Int),
		PetersburgBlock:         new(big.Int),
		IstanbulBlock:           new(big.Int),
		MuirGlacierBlock:        new(big.Int),
		BerlinBlock:             new(big.Int),
		LondonBlock:             new(big.Int),
		ArrowGlacierBlock:       new(big.Int),
		GrayGlacierBlock:        new(big.Int),
		MergeNetsplitBlock:      new(big.Int),
		TerminalTotalDifficulty: new(big.Int),
		BedrockBlock:            new(big.Int),
		RegolithTime:            new(uint64),
		ShanghaiTime:            forks.CanyonTime,
		CancunTime:              forks.EcotoneTime,
		PragueTime:              forks.IsthmusTime,
		CanyonTime:              forks.CanyonTime,
		EcotoneTime:             forks.EcotoneTime,
		FjordTime:               forks.FjordTime,
		GraniteTime:             forks.GraniteTime,
		HoloceneTime:            forks.HoloceneTime,
		IsthmusTime:             forks.IsthmusTime,
		JovianTime:              forks.JovianTime,
		InteropTime:             forks.InteropTime,
	}
	if op := c.Optimism; op != nil {
		cfg.Optimism = &opparams.OptimismConfig{
			EIP1559Elasticity:  op.EIP1559Elasticity,
			EIP1559Denominator: op.EIP1559Denominator,
		}
		if op.EIP1559DenominatorCanyon != nil {
			denominator := *op.EIP1559DenominatorCanyon
			cfg.Optimism.EIP1559DenominatorCanyon = &denominator
		}
	}
	// OP Mainnet has pre-Bedrock history.
	if c.ChainID == 10 {
		const bedrock = 105_235_063
		cfg.BerlinBlock = big.NewInt(3_950_000)
		cfg.LondonBlock = big.NewInt(bedrock)
		cfg.ArrowGlacierBlock = big.NewInt(bedrock)
		cfg.GrayGlacierBlock = big.NewInt(bedrock)
		cfg.MergeNetsplitBlock = big.NewInt(bedrock)
		cfg.BedrockBlock = big.NewInt(bedrock)
	}
	return cfg
}
