package eth

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
)

// EncodeReceipts encodes a list of receipts into raw receipts. Some non-consensus meta-data may be lost.
func EncodeReceipts(elems []*types.Receipt) ([]hexutil.Bytes, error) {
	out := make([]hexutil.Bytes, len(elems))
	for i, el := range elems {
		dat, err := el.MarshalBinary()
		if err != nil {
			return nil, fmt.Errorf("failed to marshal receipt %d: %w", i, err)
		}
		out[i] = dat
	}
	return out, nil
}

// DecodeRawReceipts decodes receipts and adds additional blocks metadata.
// The contract-deployment addresses are not set however (high cost, depends on nonce values, unused by op-node).
func DecodeRawReceipts(block BlockID, rawReceipts []hexutil.Bytes, txHashes []common.Hash) ([]*types.Receipt, error) {
	decoded, err := DecodeRawL2Receipts(block, rawReceipts, txHashes)
	if err != nil {
		return nil, err
	}
	// The shared L1/L2 provider needs standard execution fields and logs.
	result := make([]*types.Receipt, len(decoded))
	for i, r := range decoded {
		result[i] = &r.Receipt
	}
	return result, nil
}

// DecodeRawL2Receipts retains the deposit nonce from the wire envelope.
// Fees and token ratios are RPC metadata and are absent from raw receipts.
func DecodeRawL2Receipts(block BlockID, rawReceipts []hexutil.Bytes, txHashes []common.Hash) ([]*optypes.Receipt, error) {
	if len(rawReceipts) != len(txHashes) {
		return nil, fmt.Errorf("got %d raw receipts, but expected %d", len(rawReceipts), len(txHashes))
	}
	result := make([]*optypes.Receipt, len(rawReceipts))
	totalIndex := uint(0)
	prevCumulativeGasUsed := uint64(0)
	for i, r := range rawReceipts {
		var x optypes.Receipt
		if err := x.UnmarshalBinary(r); err != nil {
			return nil, fmt.Errorf("failed to decode receipt %d: %w", i, err)
		}
		x.TxHash = txHashes[i]
		x.BlockHash = block.Hash
		x.BlockNumber = new(big.Int).SetUint64(block.Number)
		x.TransactionIndex = uint(i)
		if x.CumulativeGasUsed < prevCumulativeGasUsed {
			return nil, fmt.Errorf("receipt %d has decreasing cumulative gas used", i)
		}
		x.GasUsed = x.CumulativeGasUsed - prevCumulativeGasUsed
		// contract address meta-data is not computed.
		prevCumulativeGasUsed = x.CumulativeGasUsed
		for _, l := range x.Logs {
			l.BlockNumber = block.Number
			l.TxHash = x.TxHash
			l.TxIndex = uint(i)
			l.BlockHash = block.Hash
			l.Index = totalIndex
			totalIndex += 1
		}
		result[i] = &x
	}
	return result, nil
}

// Assumes receipts are sorted by transaction index.
func GetLogAtIndex(receipts []*types.Receipt, logIndex uint) (*types.Log, error) {
	// Find the receipt that might contain our log
	for _, rec := range receipts {
		if len(rec.Logs) > 0 {
			firstLogIndex := rec.Logs[0].Index
			lastLogIndex := rec.Logs[len(rec.Logs)-1].Index
			if firstLogIndex <= logIndex && logIndex <= lastLogIndex {
				return rec.Logs[logIndex-firstLogIndex], nil
			}
		}
	}
	return nil, fmt.Errorf("internal error: log index %d not found in receipts", logIndex)
}
