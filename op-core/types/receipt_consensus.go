package types

import (
	"bytes"
	"fmt"
	"io"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rlp"
)

// Mantle does not append an OP Canyon receipt version.
type depositReceiptRLP struct {
	PostStateOrStatus []byte
	CumulativeGasUsed uint64
	Bloom             types.Bloom
	Logs              []*types.Log
	DepositNonce      *uint64 `rlp:"optional"`
}

func encodeDepositReceipt(w io.Writer, r *types.Receipt, nonce *uint64) error {
	status := r.PostState
	if len(status) == 0 && r.Status != types.ReceiptStatusFailed {
		status = []byte{1}
	}
	return rlp.Encode(w, &depositReceiptRLP{status, r.CumulativeGasUsed, r.Bloom, r.Logs, nonce})
}

// ReceiptTrie encodes the receipt fields committed to the block header.
// A deposit leaf always has four fields, even when the wire receipt has a nonce.
type ReceiptTrie types.Receipts

func (rs ReceiptTrie) Len() int { return len(rs) }

func (rs ReceiptTrie) EncodeIndex(i int, w *bytes.Buffer) {
	if rs[i].Type != DepositTxType {
		types.Receipts(rs).EncodeIndex(i, w)
		return
	}
	w.WriteByte(DepositTxType)
	// As in geth, the trie interface cannot return errors. Invalid encoding
	// will fail verification against the header's receipts root.
	_ = encodeDepositReceipt(w, rs[i], nil)
}

func (r *Receipt) MarshalBinary() ([]byte, error) {
	if r.Type != DepositTxType {
		return r.Receipt.MarshalBinary()
	}
	var buf bytes.Buffer
	buf.WriteByte(DepositTxType)
	if err := encodeDepositReceipt(&buf, &r.Receipt, r.DepositNonce); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (r *Receipt) UnmarshalBinary(raw []byte) error {
	var out Receipt
	if len(raw) == 0 || raw[0] != DepositTxType {
		if err := out.Receipt.UnmarshalBinary(raw); err != nil {
			return err
		}
		*r = out
		return nil
	}
	var data depositReceiptRLP
	if err := rlp.DecodeBytes(raw[1:], &data); err != nil {
		return fmt.Errorf("invalid deposit receipt: %w", err)
	}
	switch {
	case len(data.PostStateOrStatus) == 0:
		out.Status = types.ReceiptStatusFailed
	case bytes.Equal(data.PostStateOrStatus, []byte{1}):
		out.Status = types.ReceiptStatusSuccessful
	case len(data.PostStateOrStatus) == common.HashLength:
		out.PostState = data.PostStateOrStatus
	default:
		return fmt.Errorf("invalid receipt status %x", data.PostStateOrStatus)
	}
	out.Type = DepositTxType
	out.CumulativeGasUsed, out.Bloom, out.Logs = data.CumulativeGasUsed, data.Bloom, data.Logs
	out.DepositNonce = data.DepositNonce
	*r = out
	return nil
}

// EncodeRLP wraps a typed receipt in an RLP string for receipt lists.
func (r *Receipt) EncodeRLP(w io.Writer) error {
	if r.Type != DepositTxType {
		return r.Receipt.EncodeRLP(w)
	}
	raw, err := r.MarshalBinary()
	if err != nil {
		return err
	}
	return rlp.Encode(w, raw)
}

func (r *Receipt) DecodeRLP(s *rlp.Stream) error {
	kind, _, err := s.Kind()
	if err != nil {
		return err
	}
	if kind == rlp.List {
		var base types.Receipt
		if err := base.DecodeRLP(s); err != nil {
			return err
		}
		*r = Receipt{Receipt: base}
		return nil
	}
	raw, err := s.Bytes()
	if err != nil {
		return err
	}
	if len(raw) < 2 || raw[0] >= 0x80 {
		return fmt.Errorf("invalid typed receipt")
	}
	return r.UnmarshalBinary(raw)
}
