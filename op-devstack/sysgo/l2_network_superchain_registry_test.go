package sysgo

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-node/chaincfg"
)

func TestRegistryGenesis(t *testing.T) {
	for _, name := range chaincfg.AvailableNetworks() {
		t.Run(name, func(t *testing.T) {
			cfg, err := chaincfg.GetRollupConfig(name)
			require.NoError(t, err)
			genesis, err := registryGenesis(cfg.L2ChainID.Uint64())
			require.NoError(t, err)
			require.Equal(t, cfg.L2ChainID, genesis.Config.ChainID)
			require.NotNil(t, genesis.Config.Optimism)
			require.Equal(t, cfg.CanyonTime, genesis.Config.CanyonTime)
			require.Equal(t, cfg.CanyonTime, genesis.Config.ShanghaiTime)
			require.Equal(t, cfg.EcotoneTime, genesis.Config.CancunTime)
			require.Equal(t, cfg.IsthmusTime, genesis.Config.PragueTime)
		})
	}
}
