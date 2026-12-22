package superutil

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadOPStackChainConfigFromChainID(t *testing.T) {
	t.Run("mainnet", func(t *testing.T) {
		chainID := uint64(10)
		cfg, err := LoadOPStackChainConfigFromChainID(chainID)
		require.NoError(t, err)
		require.Equal(t, chainID, cfg.ChainID.Uint64())
		require.Equal(t, int64(3_950_000), cfg.BerlinBlock.Int64())
		require.Equal(t, int64(105_235_063), cfg.BedrockBlock.Int64())
		require.Equal(t, cfg.BedrockBlock, cfg.LondonBlock)
		require.Equal(t, uint64(0), *cfg.RegolithTime)
		require.Equal(t, cfg.CanyonTime, cfg.ShanghaiTime)
		require.Equal(t, cfg.EcotoneTime, cfg.CancunTime)
		require.Equal(t, cfg.IsthmusTime, cfg.PragueTime)
		require.Equal(t, uint64(1_746_806_401), *cfg.PragueTime)
		require.Equal(t, uint64(250), *cfg.Optimism.EIP1559DenominatorCanyon)
	})

	t.Run("nonexistent chain", func(t *testing.T) {
		chainID := uint64(23409527340)
		cfg, err := LoadOPStackChainConfigFromChainID(chainID)
		require.Error(t, err)
		require.Nil(t, cfg)
	})
}
