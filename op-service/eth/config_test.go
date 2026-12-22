package eth

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/consensus/misc/eip4844"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

func TestL1ChainConfigByChainID(t *testing.T) {
	tc := []struct {
		chainID                        uint64
		expectedDepositContractAddress common.Address
		shouldBeNil                    bool
	}{
		{1, common.HexToAddress("0x00000000219ab540356cbb839cbe05303d7705fa"), false},        // Mainnet
		{11155111, common.HexToAddress("0x7f02c3e3c98b133055b8b348b2ac625669ed295d"), false}, // Sepolia
		{17000, common.HexToAddress("0x4242424242424242424242424242424242424242"), false},    // Holesky
		{560048, common.HexToAddress("0x00000000219ab540356cBB839Cbe05303d7705Fa"), false},   // Hoodi
		{560049, common.HexToAddress("0xdeadbeef"), true},                                    // Unknown
	}
	for _, tc := range tc {
		config := L1ChainConfigByChainID(ChainIDFromUInt64(tc.chainID))

		if tc.shouldBeNil {
			require.Nil(t, config)
		} else {
			require.Equal(t, tc.expectedDepositContractAddress, config.DepositContractAddress)
		}
	}
}

func TestHoleskyBlobSchedule(t *testing.T) {
	cfg := L1ChainConfigByChainID(ChainIDFromUInt64(17000))
	require.NotNil(t, cfg)
	require.NoError(t, cfg.CheckConfigForkOrder())
	require.Equal(t, uint64(1696000704), *cfg.ShanghaiTime)

	// Expected max blobs and base fees from Mantle op-geth v1.6.4 with
	// nonzero excess gas, so changes to the update fraction are visible.
	excess := uint64(20_000_000)
	var previousMax int
	for _, tc := range []struct {
		name       string
		activation *uint64
		timestamp  uint64
		maxBlobs   int
		fee        uint64
	}{
		{"Cancun", cfg.CancunTime, 1707305664, 6, 399},
		{"Prague", cfg.PragueTime, 1740434112, 9, 54},
		{"Osaka", cfg.OsakaTime, 1759308480, 9, 54},
		{"BPO1", cfg.BPO1Time, 1759800000, 15, 10},
		{"BPO2", cfg.BPO2Time, 1760389824, 21, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NotNil(t, tc.activation)
			require.Equal(t, tc.timestamp, *tc.activation)
			require.Equal(t, previousMax, eip4844.MaxBlobsPerBlock(cfg, tc.timestamp-1))
			require.Equal(t, tc.maxBlobs, eip4844.MaxBlobsPerBlock(cfg, tc.timestamp))
			fee := eip4844.CalcBlobFee(cfg, &types.Header{Time: tc.timestamp, ExcessBlobGas: &excess})
			require.Equal(t, tc.fee, fee.Uint64())
		})
		previousMax = tc.maxBlobs
	}
}
