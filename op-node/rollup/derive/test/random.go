package test

import (
	"math/big"
	"math/rand"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testutils"
	"github.com/ethereum-optimism/optimism/op-service/testutils/opgethtest"
)

// RandomL2Block returns a random block whose first transaction is a random pre-Ecotone upgrade
// L1 Info Deposit transaction.
func RandomL2Block(rng *rand.Rand, txCount int, t time.Time) (*types.Block, []*types.Receipt) {
	l1Info := eth.HeaderBlockInfo(testutils.RandomHeader(rng))
	rollupCfg := rollup.Config{}
	if testutils.RandomBool(rng) {
		t := uint64(0)
		rollupCfg.RegolithTime = &t
	}
	l1InfoTx, err := derive.L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, eth.SystemConfig{}, 0, l1Info, 0)
	if err != nil {
		panic("L1InfoDeposit: " + err.Error())
	}
	if t.IsZero() {
		return testutils.RandomBlockPrependTxs(rng, txCount, opgethtest.Deposit(l1InfoTx))
	} else {
		return testutils.RandomBlockPrependTxsWithTime(rng, txCount, uint64(t.Unix()), opgethtest.Deposit(l1InfoTx))
	}

}

func RandomL2BlockWithChainId(rng *rand.Rand, txCount int, chainId *big.Int) *types.Block {
	return RandomL2BlockWithChainIdAndTime(rng, txCount, chainId, time.Time{})
}

func RandomL2BlockWithChainIdAndTime(rng *rand.Rand, txCount int, chainId *big.Int, t time.Time) *types.Block {
	signer := optypes.NewIsthmusSigner(chainId)
	block, _ := RandomL2Block(rng, 0, t)
	txs := []*types.Transaction{block.Transactions()[0]} // L1 info deposit TX
	for i := 0; i < txCount; i++ {
		txs = append(txs, testutils.RandomTx(rng, big.NewInt(int64(rng.Uint32())), signer))
	}
	return block.WithBody(types.Body{Transactions: txs})
}
