package e2eutils

import (
	"encoding/hex"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-core/predeploys"
	"github.com/ethereum-optimism/optimism/op-e2e/config"
)

func TestWriteDefaultJWT(t *testing.T) {
	jwtPath := WriteDefaultJWT(t)
	data, err := os.ReadFile(jwtPath)
	require.NoError(t, err)
	require.Equal(t, "0x"+hex.EncodeToString(testingJWTSecret[:]), string(data))
}

func TestSetup(t *testing.T) {
	tp := &TestParams{
		MaxSequencerDrift:   40,
		SequencerWindowSize: 120,
		ChannelTimeout:      120,
		L1BlockTime:         15,
		AllocType:           config.DefaultAllocType,
	}
	dp := MakeMantleDeployParams(t, tp)
	dp.DeployConfig.GasPriceOracleTokenRatio = 17
	alloc := &AllocParams{
		PrefundTestUsers: true,
		L2Alloc:          types.GenesisAlloc{dp.Addresses.Bob: {Balance: Ether(42)}},
	}
	sd := SetupMantleNormal(t, dp, alloc)
	require.NotNil(t, sd.RollupCfg.ChainOpConfig)
	require.Equal(t, dp.DeployConfig.EIP1559Elasticity, sd.RollupCfg.ChainOpConfig.EIP1559Elasticity)
	require.Equal(t, dp.DeployConfig.EIP1559Denominator, sd.RollupCfg.ChainOpConfig.EIP1559Denominator)
	require.Equal(t, dp.DeployConfig.EIP1559Denominator, *sd.RollupCfg.ChainOpConfig.EIP1559DenominatorCanyon)

	require.Contains(t, sd.L1Cfg.Alloc, dp.Addresses.Alice)
	require.Equal(t, sd.L1Cfg.Alloc[dp.Addresses.Alice].Balance, Ether(1e12))

	require.Contains(t, sd.L2Cfg.Alloc, dp.Addresses.Alice)
	require.Equal(t, sd.L2Cfg.Alloc[dp.Addresses.Alice].Balance, Ether(1e12))

	require.Equal(t, Ether(42), sd.L2Cfg.Alloc[dp.Addresses.Bob].Balance)
	require.Equal(t, common.BigToHash(big.NewInt(17)), sd.L2Cfg.Alloc[predeploys.GasPriceOracleAddr].Storage[common.Hash{}])
	require.Equal(t, sd.RollupCfg.Genesis.L2.Hash, sd.L2Cfg.ToBlock().Hash())

	expAllocs := config.L1Deployments(tp.AllocType)
	require.Contains(t, sd.L1Cfg.Alloc, expAllocs.AddressManager)
	require.Contains(t, sd.L2Cfg.Alloc, predeploys.L1BlockAddr)
}
