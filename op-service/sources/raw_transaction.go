package sources

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
)

// RawTransactions stores the canonical transaction bytes in block order.
// Deposit RPC nonces are metadata and must not enter the transaction trie.
type RawTransactions []hexutil.Bytes

func (txs RawTransactions) Len() int { return len(txs) }

func (txs RawTransactions) EncodeIndex(i int, w *bytes.Buffer) {
	w.Write(txs[i])
}

func (txs *RawTransactions) UnmarshalJSON(input []byte) error {
	var objects []json.RawMessage
	if err := json.Unmarshal(input, &objects); err != nil {
		return err
	}
	out := make(RawTransactions, len(objects))
	for i, object := range objects {
		raw, err := decodeRPCTransaction(object)
		if err != nil {
			return fmt.Errorf("invalid block transaction %d: %w", i, err)
		}
		out[i] = raw
	}
	*txs = out
	return nil
}

func decodeRPCTransaction(input []byte) ([]byte, error) {
	var meta struct {
		Type hexutil.Uint64 `json:"type"`
	}
	if err := json.Unmarshal(input, &meta); err != nil {
		return nil, err
	}
	switch meta.Type {
	case optypes.DepositTxType:
		var deposit optypes.DepositTx
		if err := json.Unmarshal(input, &deposit); err != nil {
			return nil, err
		}
		return deposit.MarshalBinary()
	case types.LegacyTxType, types.AccessListTxType, types.DynamicFeeTxType, types.BlobTxType, types.SetCodeTxType:
		var tx types.Transaction
		if err := tx.UnmarshalJSON(input); err != nil {
			return nil, err
		}
		return tx.MarshalBinary()
	default:
		return nil, fmt.Errorf("%w: %#x", types.ErrTxTypeNotSupported, uint64(meta.Type))
	}
}
