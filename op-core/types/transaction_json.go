package types

import (
	"encoding/json"
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// txJSON mirrors the Mantle deposit RPC fields. Gas price and signature
// fields are included to reject invalid deposits before hashing them.
type txJSON struct {
	Type                 *hexutil.Uint64    `json:"type"`
	Nonce                *hexutil.Uint64    `json:"nonce"`
	To                   *common.Address    `json:"to"`
	Gas                  *hexutil.Uint64    `json:"gas"`
	GasPrice             *hexutil.Big       `json:"gasPrice"`
	MaxPriorityFeePerGas *hexutil.Big       `json:"maxPriorityFeePerGas"`
	MaxFeePerGas         *hexutil.Big       `json:"maxFeePerGas"`
	Value                *hexutil.Big       `json:"value"`
	Input                *hexutil.Bytes     `json:"input"`
	AccessList           *[]json.RawMessage `json:"accessList,omitempty"`
	V                    *hexutil.Big       `json:"v"`
	R                    *hexutil.Big       `json:"r"`
	S                    *hexutil.Big       `json:"s"`

	// Deposit transaction fields
	SourceHash *common.Hash    `json:"sourceHash,omitempty"`
	From       *common.Address `json:"from,omitempty"`
	Mint       *hexutil.Big    `json:"mint,omitempty"`
	EthValue   *hexutil.Big    `json:"ethValue,omitempty"`
	EthTxValue *hexutil.Big    `json:"ethTxValue,omitempty"`
	IsSystemTx *bool           `json:"isSystemTx,omitempty"`

	// Only used for encoding:
	Hash common.Hash `json:"hash"`
}

func isNonZero(v *hexutil.Big) bool {
	return v != nil && v.ToInt().Sign() != 0
}

func nonZeroSignature(dec *txJSON) bool {
	return isNonZero(dec.V) || isNonZero(dec.R) || isNonZero(dec.S)
}

// MarshalJSON encodes the deposit transaction in op-geth's RPC transaction
// format, including the transaction hash. The nonce is always null: the
// effective deposit nonce that mined deposits carry on the RPC wire is not
// part of this type (or of the canonical encoding), so a decode/encode
// round-trip does not preserve it.
func (d *DepositTx) MarshalJSON() ([]byte, error) {
	typ := hexutil.Uint64(DepositTxType)
	// A nil Value is valid for the binary codec and encodes like zero; the JSON
	// field is required on decode, so normalize nil to zero (as op-geth does).
	value := d.Value
	if value == nil {
		value = new(big.Int)
	}
	enc := &txJSON{
		Type:       &typ,
		To:         d.To,
		Gas:        (*hexutil.Uint64)(&d.Gas),
		Value:      (*hexutil.Big)(value),
		Input:      (*hexutil.Bytes)(&d.Data),
		SourceHash: &d.SourceHash,
		From:       &d.From,
		IsSystemTx: &d.IsSystemTransaction,
		EthValue:   (*hexutil.Big)(d.EthValue),
		EthTxValue: (*hexutil.Big)(d.EthTxValue),
		Hash:       d.Hash(),
	}
	if d.Mint != nil {
		enc.Mint = (*hexutil.Big)(d.Mint)
	}
	return json.Marshal(enc)
}

// UnmarshalJSON decodes a deposit transaction from op-geth's RPC transaction
// format, applying the same field validation as op-geth. A nonce field — the
// effective deposit nonce that post-Regolith RPC responses carry — is accepted
// and ignored: it is not part of the canonical transaction encoding.
func (d *DepositTx) UnmarshalJSON(input []byte) error {
	var dec txJSON
	if err := json.Unmarshal(input, &dec); err != nil {
		return err
	}
	if dec.Type == nil || *dec.Type != hexutil.Uint64(DepositTxType) {
		return errors.New("transaction type is not deposit")
	}
	if dec.AccessList != nil || dec.MaxFeePerGas != nil || dec.MaxPriorityFeePerGas != nil {
		return errors.New("unexpected field(s) in deposit transaction")
	}
	if isNonZero(dec.GasPrice) {
		return errors.New("deposit transaction GasPrice must be 0")
	}
	if nonZeroSignature(&dec) {
		return errors.New("deposit transaction signature must be 0 or unset")
	}
	switch {
	case dec.Gas == nil:
		return errors.New("missing required field 'gas' for txdata")
	case dec.Value == nil:
		return errors.New("missing required field 'value' in transaction")
	case dec.Input == nil:
		return errors.New("missing required field 'input' in transaction")
	case dec.From == nil:
		return errors.New("missing required field 'from' in transaction")
	case dec.SourceHash == nil:
		return errors.New("missing required field 'sourceHash' in transaction")
	}
	*d = DepositTx{
		SourceHash: *dec.SourceHash, From: *dec.From, To: dec.To,
		Mint: (*big.Int)(dec.Mint), Value: (*big.Int)(dec.Value), Gas: uint64(*dec.Gas),
		IsSystemTransaction: dec.IsSystemTx != nil && *dec.IsSystemTx,
		EthValue:            (*big.Int)(dec.EthValue), Data: *dec.Input, EthTxValue: (*big.Int)(dec.EthTxValue),
	}
	return nil
}
