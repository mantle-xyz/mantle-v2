package types

import (
	"encoding/json"
	"math/big"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
)

// Receipt adds Mantle RPC fields to the Ethereum receipt. The deposit nonce
// is part of the binary envelope but never part of the Mantle receipt trie.
type Receipt struct {
	types.Receipt
	// DepositNonce was introduced in Regolith to store the actual nonce used by
	// deposit transactions.
	DepositNonce *uint64 `json:"depositNonce,omitempty"`
	// L1GasPrice is present from pre-bedrock; the L1 base fee after Bedrock.
	L1GasPrice *big.Int `json:"l1GasPrice,omitempty"`
	TokenRatio *big.Int `json:"tokenRatio,omitempty"`
	// L1BlobBaseFee is nil prior to the Ecotone hardfork.
	L1BlobBaseFee *big.Int `json:"l1BlobBaseFee,omitempty"`
	// L1GasUsed is present from pre-bedrock, deprecated as of Fjord.
	L1GasUsed *big.Int `json:"l1GasUsed,omitempty"`
	// L1Fee is present from pre-bedrock.
	L1Fee *big.Int `json:"l1Fee,omitempty"`
	// FeeScalar is present from pre-bedrock to Ecotone; nil after Ecotone.
	FeeScalar *big.Float `json:"l1FeeScalar,omitempty"`
	// L1BaseFeeScalar is nil prior to the Ecotone hardfork.
	L1BaseFeeScalar *uint64 `json:"l1BaseFeeScalar,omitempty"`
	// L1BlobBaseFeeScalar is nil prior to the Ecotone hardfork.
	L1BlobBaseFeeScalar *uint64 `json:"l1BlobBaseFeeScalar,omitempty"`
	// OperatorFeeScalar is nil prior to the Isthmus hardfork.
	OperatorFeeScalar *uint64 `json:"operatorFeeScalar,omitempty"`
	// OperatorFeeConstant is nil prior to the Isthmus hardfork.
	OperatorFeeConstant *uint64 `json:"operatorFeeConstant,omitempty"`
	// DAFootprintGasScalar is nil prior to the Jovian hardfork.
	DAFootprintGasScalar *uint64 `json:"daFootprintGasScalar,omitempty"`
}

// receiptOpFields is the wire representation of the OP Stack receipt extensions.
type receiptOpFields struct {
	DepositNonce         *hexutil.Uint64 `json:"depositNonce"`
	L1GasPrice           *hexutil.Big    `json:"l1GasPrice"`
	TokenRatio           *hexutil.Big    `json:"tokenRatio"`
	L1BlobBaseFee        *hexutil.Big    `json:"l1BlobBaseFee"`
	L1GasUsed            *hexutil.Big    `json:"l1GasUsed"`
	L1Fee                *hexutil.Big    `json:"l1Fee"`
	FeeScalar            *big.Float      `json:"l1FeeScalar"`
	L1BaseFeeScalar      *hexutil.Uint64 `json:"l1BaseFeeScalar"`
	L1BlobBaseFeeScalar  *hexutil.Uint64 `json:"l1BlobBaseFeeScalar"`
	OperatorFeeScalar    *hexutil.Uint64 `json:"operatorFeeScalar"`
	OperatorFeeConstant  *hexutil.Uint64 `json:"operatorFeeConstant"`
	DAFootprintGasScalar *hexutil.Uint64 `json:"daFootprintGasScalar"`
}

// UnmarshalJSON decodes both the embedded go-ethereum receipt and the OP Stack
// extension fields from the same JSON object.
func (r *Receipt) UnmarshalJSON(input []byte) error {
	var base types.Receipt
	if err := json.Unmarshal(input, &base); err != nil {
		return err
	}
	var dec receiptOpFields
	if err := json.Unmarshal(input, &dec); err != nil {
		return err
	}
	r.Receipt = base
	r.TokenRatio = (*big.Int)(dec.TokenRatio)
	r.DepositNonce = (*uint64)(dec.DepositNonce)
	r.L1GasPrice = (*big.Int)(dec.L1GasPrice)
	r.L1BlobBaseFee = (*big.Int)(dec.L1BlobBaseFee)
	r.L1GasUsed = (*big.Int)(dec.L1GasUsed)
	r.L1Fee = (*big.Int)(dec.L1Fee)
	r.FeeScalar = dec.FeeScalar
	r.L1BaseFeeScalar = (*uint64)(dec.L1BaseFeeScalar)
	r.L1BlobBaseFeeScalar = (*uint64)(dec.L1BlobBaseFeeScalar)
	r.OperatorFeeScalar = (*uint64)(dec.OperatorFeeScalar)
	r.OperatorFeeConstant = (*uint64)(dec.OperatorFeeConstant)
	r.DAFootprintGasScalar = (*uint64)(dec.DAFootprintGasScalar)
	return nil
}

// MarshalJSON encodes the embedded go-ethereum receipt and merges the OP Stack
// extension fields into the same JSON object, so the encoding round-trips.
func (r Receipt) MarshalJSON() ([]byte, error) {
	base, err := json.Marshal(&r.Receipt)
	if err != nil {
		return nil, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(base, &obj); err != nil {
		return nil, err
	}
	extra, err := json.Marshal(&receiptOpFields{
		TokenRatio:           (*hexutil.Big)(r.TokenRatio),
		DepositNonce:         (*hexutil.Uint64)(r.DepositNonce),
		L1GasPrice:           (*hexutil.Big)(r.L1GasPrice),
		L1BlobBaseFee:        (*hexutil.Big)(r.L1BlobBaseFee),
		L1GasUsed:            (*hexutil.Big)(r.L1GasUsed),
		L1Fee:                (*hexutil.Big)(r.L1Fee),
		FeeScalar:            r.FeeScalar,
		L1BaseFeeScalar:      (*hexutil.Uint64)(r.L1BaseFeeScalar),
		L1BlobBaseFeeScalar:  (*hexutil.Uint64)(r.L1BlobBaseFeeScalar),
		OperatorFeeScalar:    (*hexutil.Uint64)(r.OperatorFeeScalar),
		OperatorFeeConstant:  (*hexutil.Uint64)(r.OperatorFeeConstant),
		DAFootprintGasScalar: (*hexutil.Uint64)(r.DAFootprintGasScalar),
	})
	if err != nil {
		return nil, err
	}
	var extraObj map[string]json.RawMessage
	if err := json.Unmarshal(extra, &extraObj); err != nil {
		return nil, err
	}
	// The legacy backend can also encode these fields on the embedded
	// receipt. A cleared extension must not reappear from that copy.
	for k, v := range extraObj {
		if string(v) == "null" {
			delete(obj, k)
			continue
		}
		obj[k] = v
	}
	return json.Marshal(obj)
}
