package batcher

import (
	"math/big"
	"testing"

	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-service/eth"
)

// Keep the geth fixtures used by the channel tests outside the batcher read path.
func ToSizedBlock(block *types.Block) SizedBlock {
	return newSizedPayload(testPayload(block))
}

func testPayload(block *types.Block) *eth.ExecutionPayload {
	p := &eth.ExecutionPayload{
		BlockHash: block.Hash(), BlockNumber: eth.Uint64Quantity(block.NumberU64()),
		ParentHash: block.ParentHash(), Timestamp: eth.Uint64Quantity(block.Time()),
	}
	for _, tx := range block.Transactions() {
		raw, err := tx.MarshalBinary()
		if err != nil {
			panic(err)
		}
		p.Transactions = append(p.Transactions, raw)
	}
	return p
}

func (s *channelManager) AddL2Block(block *types.Block) error {
	return s.addPayload(testPayload(block))
}

func TestPayloadBatchEquivalence(t *testing.T) {
	cfg := &rollup.Config{}
	for _, count := range []int{0, 1, 12} {
		block := newMiniL2BlockWithNumberParentAndL1Information(count, big.NewInt(2), common.Hash{7}, 11, 100)
		wantBatch, wantInfo, err := derive.BlockToSingularBatch(cfg, block)
		require.NoError(t, err)
		payload := testPayload(block)
		sized := newSizedPayload(payload)
		wantSize := uint64(70)
		for _, tx := range block.Transactions()[1:] {
			wantSize += tx.Size() + 2
		}
		require.Equal(t, wantSize, sized.RawSize())
		// Another deposit in the prefix must not change batch content or DA accounting.
		payload.Transactions = append([]eth.Data{payload.Transactions[0]}, payload.Transactions...)
		withDeposit := newSizedPayload(payload)
		require.Equal(t, sized.RawSize(), withDeposit.RawSize())
		require.Equal(t, sized.EstimatedDABytes(), withDeposit.EstimatedDABytes())
		gotBatch, gotInfo, err := derive.PayloadToSingularBatch(cfg, payload)
		require.NoError(t, err)
		require.Equal(t, wantBatch, gotBatch)
		require.Equal(t, wantInfo, gotInfo)
		payload.Transactions[0] = eth.Data{types.DynamicFeeTxType}
		_, _, err = derive.PayloadToSingularBatch(cfg, payload)
		require.ErrorIs(t, err, derive.ErrNotDepositTx)
	}
}
