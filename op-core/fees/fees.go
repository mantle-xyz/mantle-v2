// Package fees calculates transaction costs and DA estimates for Mantle clients.
package fees

import (
	"math/big"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
)

var (
	oneMillion               = big.NewInt(1_000_000)
	sixteen                  = big.NewInt(16)
	fjordDivisor             = big.NewInt(1_000_000_000_000)
	l1CostIntercept          = big.NewInt(-42_585_600)
	l1CostFastlzCoef         = big.NewInt(836_500)
	minTransactionSizeScaled = big.NewInt(100_000_000)
)

// RollupCostData measures a transaction's canonical EIP-2718 bytes.
type RollupCostData struct {
	Zeroes, Ones uint64
	FastLzSize   uint64
}

func NewRollupCostData(data []byte) (out RollupCostData) {
	for _, b := range data {
		if b == 0 {
			out.Zeroes++
		} else {
			out.Ones++
		}
	}
	out.FastLzSize = uint64(FlzCompressLen(data))
	return out
}

// TxRollupCostData excludes deposits from L1 cost accounting.
func TxRollupCostData(tx *types.Transaction) RollupCostData {
	if tx.Type() == optypes.DepositTxType {
		return RollupCostData{}
	}
	raw, err := tx.MarshalBinary()
	if err != nil {
		// Invalid transactions cannot be submitted in a batch.
		return RollupCostData{}
	}
	return NewRollupCostData(raw)
}

// EstimatedDASize rounds the Fjord estimate down to whole bytes.
func (cd RollupCostData) EstimatedDASize() *big.Int {
	return new(big.Int).Div(cd.estimatedDASizeScaled(), oneMillion)
}

// L1CostBedrock applies Mantle's token ratio before the final integer division.
func L1CostBedrock(rollupDataGas uint64, l1BaseFee, overhead, scalar, tokenRatio *big.Int) *big.Int {
	l1GasUsed := new(big.Int).SetUint64(rollupDataGas)
	l1GasUsed = l1GasUsed.Add(l1GasUsed, overhead)
	l1Cost := l1GasUsed.Mul(l1GasUsed, l1BaseFee)
	l1Cost = l1Cost.Mul(l1Cost, scalar)
	l1Cost = l1Cost.Mul(l1Cost, tokenRatio)
	return l1Cost.Div(l1Cost, oneMillion)
}

// OperatorCostIsthmus computes the txinclude budget using full-width RPC values.
func OperatorCostIsthmus(gasUsed uint64, scalar, constant *big.Int) *big.Int {
	cost := new(big.Int).SetUint64(gasUsed)
	cost.Mul(cost, scalar).Div(cost, oneMillion)
	return cost.Add(cost, constant)
}

// NewL1CostFuncFjord returns the L1 fee and calldata gas used. Keep the
// fractional size until the final division. The fee excludes token conversion.
func NewL1CostFuncFjord(l1BaseFee, l1BlobBaseFee, baseFeeScalar, blobFeeScalar *big.Int) func(RollupCostData) (*big.Int, *big.Int) {
	return func(costData RollupCostData) (fee, calldataGasUsed *big.Int) {
		// Fjord L1 cost function:
		// l1FeeScaled = baseFeeScalar*l1BaseFee*16 + blobFeeScalar*l1BlobBaseFee
		// estimatedSize = max(minTransactionSize, intercept + fastlzCoef*fastlzSize)
		// l1Cost = estimatedSize * l1FeeScaled / 1e12

		scaledL1BaseFee := new(big.Int).Mul(baseFeeScalar, l1BaseFee)
		calldataCostPerByte := new(big.Int).Mul(scaledL1BaseFee, sixteen)
		blobCostPerByte := new(big.Int).Mul(blobFeeScalar, l1BlobBaseFee)
		l1FeeScaled := new(big.Int).Add(calldataCostPerByte, blobCostPerByte)
		estimatedSize := costData.estimatedDASizeScaled()
		l1CostScaled := new(big.Int).Mul(estimatedSize, l1FeeScaled)
		l1Cost := new(big.Int).Div(l1CostScaled, fjordDivisor)

		calldataGasUsed = new(big.Int).Mul(estimatedSize, new(big.Int).SetUint64(params.TxDataNonZeroGasEIP2028))
		calldataGasUsed.Div(calldataGasUsed, oneMillion)

		return l1Cost, calldataGasUsed
	}
}

func (cd RollupCostData) estimatedDASizeScaled() *big.Int {
	fastLzSize := new(big.Int).SetUint64(cd.FastLzSize)
	estimatedSize := new(big.Int).Add(l1CostIntercept, new(big.Int).Mul(l1CostFastlzCoef, fastLzSize))

	if estimatedSize.Cmp(minTransactionSizeScaled) < 0 {
		estimatedSize.Set(minTransactionSizeScaled)
	}
	return estimatedSize
}
