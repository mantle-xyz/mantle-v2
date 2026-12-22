package derive

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/params"
	"github.com/stretchr/testify/require"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testutils"
)

func TestPayloadL1Info(t *testing.T) {
	cfg := &rollup.Config{}
	origin := &testutils.MockBlockInfo{InfoHash: common.Hash{0xab}, InfoNum: 19, InfoBaseFee: big.NewInt(7)}
	sys := eth.SystemConfig{BatcherAddr: common.Address{0xcd}, GasLimit: 30_000_000}
	raw, err := L1InfoDepositBytes(cfg, params.MergedTestChainConfig, sys, 3, origin, 4)
	require.NoError(t, err)

	payload := &eth.ExecutionPayload{
		BlockNumber: 2, Timestamp: 4, GasLimit: eth.Uint64Quantity(sys.GasLimit),
		Transactions: []eth.Data{raw},
	}
	ref, err := PayloadToBlockRef(cfg, payload)
	require.NoError(t, err)
	require.Equal(t, eth.BlockID{Hash: origin.Hash(), Number: origin.NumberU64()}, ref.L1Origin)
	require.Equal(t, uint64(3), ref.SequenceNumber)
	got, err := PayloadToSystemConfig(cfg, payload)
	require.NoError(t, err)
	require.Equal(t, sys.BatcherAddr, got.BatcherAddr)
	require.Equal(t, sys.GasLimit, got.GasLimit)

	emptyDeposit, err := (&optypes.DepositTx{}).MarshalBinary()
	require.NoError(t, err)
	for name, txs := range map[string][]eth.Data{
		"missing":         nil,
		"empty":           {{}},
		"wrong type":      {append(eth.Data{2}, raw[1:]...)},
		"truncated":       {raw[:len(raw)-1]},
		"missing L1 info": {emptyDeposit},
	} {
		t.Run(name, func(t *testing.T) {
			payload.Transactions = txs
			_, err := PayloadToBlockRef(cfg, payload)
			require.Error(t, err)
			_, err = PayloadToSystemConfig(cfg, payload)
			require.Error(t, err)
		})
	}
}
