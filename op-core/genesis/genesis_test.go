package genesis

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-core/predeploys"
)

func TestSkadiGenesisWithoutStorage(t *testing.T) {
	zero := uint64(0)
	g := &Genesis{Config: &params.ChainConfig{
		ChainID: big.NewInt(5000), LondonBlock: new(big.Int),
		ShanghaiTime: &zero, CancunTime: &zero, PragueTime: &zero,
		Optimism: &params.OptimismConfig{}, MantleSkadiTime: &zero,
	}, Alloc: make(types.GenesisAlloc), Difficulty: new(big.Int)}
	for _, storage := range []map[common.Hash]common.Hash{nil, {}, {{1}: {}}} {
		if storage != nil {
			g.Alloc[predeploys.L2ToL1MessagePasserAddr] = types.Account{Balance: new(big.Int), Storage: storage}
		}
		require.Equal(t, types.EmptyWithdrawalsHash, *g.ToBlock().Header().WithdrawalsHash)
	}
}

func TestGenesisRejectsMissingState(t *testing.T) {
	var g Genesis
	require.ErrorContains(t, json.Unmarshal([]byte(`{"stateHash":"0x0000000000000000000000000000000000000000000000000000000000000001"}`), &g), "stateHash")
	for _, field := range []string{"gasLimit", "difficulty", "alloc"} {
		raw := map[string]any{"gasLimit": "0x1", "difficulty": "0x0", "alloc": map[string]any{}}
		delete(raw, field)
		data, err := json.Marshal(raw)
		require.NoError(t, err)
		require.ErrorContains(t, json.Unmarshal(data, &g), field)
	}
}
