package eth

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/consensus/misc/eip4844"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rlp"
)

type BlockInfo interface {
	Hash() common.Hash
	ParentHash() common.Hash
	Coinbase() common.Address
	Root() common.Hash // state-root
	NumberU64() uint64
	Time() uint64
	// MixDigest field, reused for randomness after The Merge (Bellatrix hardfork)
	MixDigest() common.Hash
	BaseFee() *big.Int
	// BlobBaseFee returns nil for pre-Cancun headers and an error if the
	// supplied blob gas cannot be priced with the active L1 schedule.
	BlobBaseFee(chainConfig *params.ChainConfig) (*big.Int, error)
	ExcessBlobGas() *uint64
	ReceiptHash() common.Hash
	GasUsed() uint64
	BlobGasUsed() *uint64
	GasLimit() uint64
	ParentBeaconRoot() *common.Hash // Dencun extension
	WithdrawalsRoot() *common.Hash  // Isthmus extension

	// HeaderRLP returns the RLP of the block header as per consensus rules
	// Returns an error if the header RLP could not be written
	HeaderRLP() ([]byte, error)
	Header() *types.Header
}

func InfoToL1BlockRef(info BlockInfo) L1BlockRef {
	return L1BlockRef{
		Hash:       info.Hash(),
		Number:     info.NumberU64(),
		ParentHash: info.ParentHash(),
		Time:       info.Time(),
	}
}

type NumberAndHash interface {
	Hash() common.Hash
	NumberU64() uint64
}

func ToBlockID(b NumberAndHash) BlockID {
	return BlockID{
		Hash:   b.Hash(),
		Number: b.NumberU64(),
	}
}

// blockInfo is a conversion type of types.Block turning it into a BlockInfo
type blockInfo struct{ *types.Block }

func (b blockInfo) BlobBaseFee(chainConfig *params.ChainConfig) (*big.Int, error) {
	return HeaderBlobBaseFee(chainConfig, b.Header())
}

func (b blockInfo) HeaderRLP() ([]byte, error) {
	return rlp.EncodeToBytes(b.Header())
}

func (b blockInfo) ParentBeaconRoot() *common.Hash {
	return b.Block.BeaconRoot()
}

func (b blockInfo) WithdrawalsRoot() *common.Hash {
	return b.Header().WithdrawalsHash
}

func BlockToInfo(b *types.Block) BlockInfo {
	return blockInfo{b}
}

var _ BlockInfo = (*blockInfo)(nil)

// headerBlockInfo is a conversion type of types.Header turning it into a
// BlockInfo, but using a cached hash value.
type headerBlockInfo struct {
	hash   common.Hash
	header *types.Header
}

var _ BlockInfo = (*headerBlockInfo)(nil)

func (h *headerBlockInfo) Hash() common.Hash {
	return h.hash
}

func (h *headerBlockInfo) ParentHash() common.Hash {
	return h.header.ParentHash
}

func (h *headerBlockInfo) Coinbase() common.Address {
	return h.header.Coinbase
}

func (h *headerBlockInfo) Root() common.Hash {
	return h.header.Root
}

func (h *headerBlockInfo) NumberU64() uint64 {
	return h.header.Number.Uint64()
}

func (h *headerBlockInfo) Time() uint64 {
	return h.header.Time
}

func (h *headerBlockInfo) MixDigest() common.Hash {
	return h.header.MixDigest
}

func (h *headerBlockInfo) BaseFee() *big.Int {
	return h.header.BaseFee
}

func (h *headerBlockInfo) BlobBaseFee(chainConfig *params.ChainConfig) (*big.Int, error) {
	return HeaderBlobBaseFee(chainConfig, h.header)
}

func (h *headerBlockInfo) ExcessBlobGas() *uint64 {
	return h.header.ExcessBlobGas
}

func (h *headerBlockInfo) ReceiptHash() common.Hash {
	return h.header.ReceiptHash
}

func (h *headerBlockInfo) GasUsed() uint64 {
	return h.header.GasUsed
}

func (h *headerBlockInfo) BlobGasUsed() *uint64 {
	return h.header.BlobGasUsed
}

func (h *headerBlockInfo) GasLimit() uint64 {
	return h.header.GasLimit
}

func (h *headerBlockInfo) ParentBeaconRoot() *common.Hash {
	return h.header.ParentBeaconRoot
}

func (h *headerBlockInfo) HeaderRLP() ([]byte, error) {
	return rlp.EncodeToBytes(h.header) // usage is rare and mostly 1-time-use, no need to cache
}

func (h *headerBlockInfo) Header() *types.Header {
	return h.header
}

func (h *headerBlockInfo) WithdrawalsRoot() *common.Hash {
	return h.header.WithdrawalsHash
}

func (h *headerBlockInfo) MarshalJSON() ([]byte, error) {
	return h.header.MarshalJSON()
}

func (h *headerBlockInfo) UnmarshalJSON(input []byte) error {
	return h.header.UnmarshalJSON(input)
}

// Match eip4844.CalcBlobFee's timestamp selection. BlobConfig(LatestFork(t))
// can pick a future BPO when Amsterdam is active but that BPO is not.
func activeBlobConfig(cfg *params.ChainConfig, timestamp uint64) *params.BlobConfig {
	if cfg == nil || cfg.BlobScheduleConfig == nil || !cfg.IsLondon(cfg.LondonBlock) {
		return nil
	}
	s := cfg.BlobScheduleConfig
	for _, fork := range [...]struct {
		start *uint64
		blob  *params.BlobConfig
	}{
		{cfg.BPO5Time, s.BPO5}, {cfg.BPO4Time, s.BPO4}, {cfg.BPO3Time, s.BPO3},
		{cfg.BPO2Time, s.BPO2}, {cfg.BPO1Time, s.BPO1},
		{cfg.PragueTime, s.Prague}, {cfg.CancunTime, s.Cancun},
	} {
		if fork.start != nil && *fork.start <= timestamp && fork.blob != nil {
			return fork.blob
		}
	}
	return nil
}

// HeaderBlobBaseFee checks the schedule before calling geth, which panics
// when the header carries excess blob gas without an active schedule.
func HeaderBlobBaseFee(cfg *params.ChainConfig, h *types.Header) (*big.Int, error) {
	if h.ExcessBlobGas == nil {
		return nil, nil
	}
	bc := activeBlobConfig(cfg, h.Time)
	if bc == nil {
		return nil, fmt.Errorf("header %v has excess blob gas but no active blob schedule at time %d", h.Number, h.Time)
	}
	// A zero blob limit still permits pricing the header's excess blob gas.
	if bc.Max < 0 {
		return nil, fmt.Errorf("negative blob limit %d at time %d", bc.Max, h.Time)
	}
	if bc.UpdateFraction == 0 {
		return nil, fmt.Errorf("zero blob fee update fraction at time %d", h.Time)
	}
	// Bound geth's exponential before evaluating it. exp(178) exceeds uint256.
	const maxBlobFeeExponent = 178
	if *h.ExcessBlobGas/bc.UpdateFraction >= maxBlobFeeExponent {
		return nil, fmt.Errorf("excess blob gas %d too large for update fraction %d", *h.ExcessBlobGas, bc.UpdateFraction)
	}
	fee := eip4844.CalcBlobFee(cfg, h)
	if fee.BitLen() > 256 {
		return nil, fmt.Errorf("blob base fee exceeds 256 bits at time %d", h.Time)
	}
	return fee, nil
}

// HeaderBlockInfo returns h as a BlockInfo implementation, with pre-cached blockhash.
func HeaderBlockInfo(h *types.Header) BlockInfo {
	return &headerBlockInfo{hash: h.Hash(), header: h}
}

// HeaderBlockInfoTrusted returns a BlockInfo, with trusted pre-cached block-hash.
func HeaderBlockInfoTrusted(hash common.Hash, h *types.Header) BlockInfo {
	return &headerBlockInfo{hash: hash, header: h}
}
