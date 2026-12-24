package batcher

import (
	"github.com/ethereum-optimism/optimism/op-core/fees"
	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum/go-ethereum/common"
)

// SizedBlock retains the same canonical bytes used for estimating and
// encoding a batch. All size accounting excludes deposit transactions.
type SizedBlock struct {
	payload          *eth.ExecutionPayload
	rawSize          uint64
	estimatedDABytes uint64
}

func newSizedPayload(payload *eth.ExecutionPayload) SizedBlock {
	b := SizedBlock{payload: payload, rawSize: 70, estimatedDABytes: 70}
	for _, raw := range payload.Transactions {
		if optypes.IsDepositTxBytes(raw) {
			continue
		}
		b.rawSize += uint64(len(raw)) + 2 // RLP list overhead
		b.estimatedDABytes += fees.NewRollupCostData(raw).EstimatedDASize().Uint64()
	}
	return b
}

func (b SizedBlock) Hash() common.Hash        { return b.payload.BlockHash }
func (b SizedBlock) NumberU64() uint64        { return uint64(b.payload.BlockNumber) }
func (b SizedBlock) RawSize() uint64          { return b.rawSize }
func (b SizedBlock) EstimatedDABytes() uint64 { return b.estimatedDABytes }
func (b SizedBlock) ParentHash() common.Hash  { return b.payload.ParentHash }
