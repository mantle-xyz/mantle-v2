package fees

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

func TestFjordRounding(t *testing.T) {
	cost := NewL1CostFuncFjord(big.NewInt(1_000_000_000), big.NewInt(123456), big.NewInt(1200), big.NewInt(34))
	// Mantle op-geth v1.6.4. At 171 compressed bytes the size is still
	// reported as 100 bytes, but the fee already exceeds the minimum.
	for _, tc := range []struct{ size, da, fee, gas uint64 }{
		{0, 100, 1920000419, 1600},
		{170, 100, 1920000419, 1600},
		{171, 100, 1928753701, 1607},
		{172, 101, 1944814505, 1620},
		{4000, 3303, 63425570346, 52854},
	} {
		cd := RollupCostData{FastLzSize: tc.size}
		fee, gas := cost(cd)
		require.Equal(t, tc.da, cd.EstimatedDASize().Uint64())
		require.Equal(t, new(big.Int).SetUint64(tc.fee), fee)
		require.Equal(t, new(big.Int).SetUint64(tc.gas), gas)
	}
}

func TestRollupCostData(t *testing.T) {
	require.Equal(t, RollupCostData{}, NewRollupCostData(nil))
	require.Equal(t, RollupCostData{Zeroes: 2, Ones: 1, FastLzSize: 4}, NewRollupCostData([]byte{0, 1, 0}))
	tx := types.NewTx(&types.DynamicFeeTx{Data: bytes.Repeat([]byte{0xab}, 1024)})
	raw, err := tx.MarshalBinary()
	require.NoError(t, err)
	cd := TxRollupCostData(tx)
	require.Equal(t, NewRollupCostData(raw), cd)
	require.Less(t, cd.FastLzSize, uint64(100))
}

func TestFeeScaling(t *testing.T) {
	require.Equal(t, big.NewInt(1), L1CostBedrock(1, big.NewInt(1), big.NewInt(0), big.NewInt(500_000), big.NewInt(3)))
	scalar := new(big.Int).Lsh(big.NewInt(1), 100)
	want := new(big.Int).Add(scalar, big.NewInt(7))
	require.Equal(t, want, OperatorCostIsthmus(1_000_000, scalar, big.NewInt(7)))
	require.Equal(t, big.NewInt(7), OperatorCostIsthmus(1, big.NewInt(999_999), big.NewInt(7)))
}

func TestFloorDataGas(t *testing.T) {
	list := types.AccessList{{StorageKeys: []common.Hash{{}, {}}}, {}}
	for _, tc := range []struct {
		amsterdam bool
		data      []byte
		list      types.AccessList
		gas       uint64
	}{
		{false, nil, nil, 21000},
		{false, []byte{0, 1, 0}, list, 21060},
		{true, nil, nil, 21000},
		{true, []byte{0, 1, 0}, nil, 21192},
		{true, []byte{0, 1, 0}, list, 21000 + 64*(3+40+64)},
	} {
		gas, err := FloorDataGas(tc.amsterdam, tc.data, tc.list)
		require.NoError(t, err)
		require.Equal(t, tc.gas, gas)
	}
}
