package bundle

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-core/superchain"
)

func TestNetworkSnapshot(t *testing.T) {
	names := ChainNames()
	require.Len(t, names, 60)
	require.IsIncreasing(t, names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			id, err := ChainIDByName(name)
			require.NoError(t, err)
			chain, err := GetChain(id)
			require.NoError(t, err)
			cfg, err := chain.Config()
			require.NoError(t, err)
			require.Equal(t, id, cfg.ChainID)
			require.Equal(t, chain.Name+"-"+chain.Network, name)
			sc, err := GetSuperchain(chain.Network)
			require.NoError(t, err)
			require.NotZero(t, sc.L1.ChainID)
			require.NotNil(t, cfg.Optimism)
			require.NotNil(t, cfg.Addresses.OptimismPortalProxy)
			require.NotNil(t, cfg.Addresses.SystemConfigProxy)
			deps, err := GetDepset(id)
			require.NoError(t, err)
			require.Contains(t, deps, strconv.FormatUint(id, 10))
		})
	}
	_, err := ChainIDByName("unknown")
	require.ErrorIs(t, err, superchain.ErrUnknownChain)
	for _, id := range []uint64{5000, 5003, 50002, 1337} {
		_, err := GetChain(id)
		require.ErrorIs(t, err, superchain.ErrUnknownChain)
	}
}

func TestMainnet(t *testing.T) {
	sc, err := GetSuperchain("mainnet")
	require.NoError(t, err)
	require.Equal(t, uint64(1), sc.L1.ChainID)
	require.Equal(t, common.HexToAddress("0x8062AbC286f5e7D9428a0Ccb9AbD71e50d93b935"), sc.ProtocolVersionsAddr)
	chain, err := GetChain(10)
	require.NoError(t, err)
	data, err := chain.GenesisData()
	require.NoError(t, err)
	require.Equal(t, "26d6886674ace363aae9179af5ee00356018cda06669145e22cc4f202e3611e4", fmt.Sprintf("%x", sha256.Sum256(data)))
}

func TestDependenciesAreIndependent(t *testing.T) {
	for _, id := range []uint64{10, 420120009} {
		chain, err := GetChain(id)
		require.NoError(t, err)
		cfg, err := chain.Config()
		require.NoError(t, err)
		deps, err := GetDepset(id)
		require.NoError(t, err)
		if id == 10 {
			require.Nil(t, cfg.Interop)
			require.Len(t, deps, 1)
		} else {
			require.Len(t, deps, 2)
			require.Contains(t, deps, "420120010")
		}
		delete(deps, strconv.FormatUint(id, 10))
		again, err := GetDepset(id)
		require.NoError(t, err)
		require.Contains(t, again, strconv.FormatUint(id, 10))
	}
}
