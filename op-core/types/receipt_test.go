package types

import (
	"bytes"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"
)

func TestMantleReceiptVectors(t *testing.T) {
	// Mantle op-geth v1.6.4 exports the nonce in binary receipts. The
	// consensus leaf and the single-receipt root are shared with op-alloy.
	const leafHash = "0x0551a11054d4944c8fc71ce9fc02fcde202a9003ccf12eb3a0349cf9c266931d"
	const root = "0xd19338b387dee74026dee1dd0c1e74b9a6a167331616c37d44419f8a1081d833"
	nonce := uint64(7)
	for _, tc := range []struct {
		nonce    *uint64
		wireHash string
	}{
		{nil, leafHash},
		{&nonce, "0xa498f61d556ff98813add85a0aee1f0e133e5b5f5beb7beaacaf06110401208b"},
	} {
		r := &Receipt{
			Receipt:      types.Receipt{Type: DepositTxType, Status: 1, CumulativeGasUsed: 21000, Logs: []*types.Log{}},
			DepositNonce: tc.nonce, TokenRatio: big.NewInt(4000),
		}
		wire, err := r.MarshalBinary()
		require.NoError(t, err)
		require.Equal(t, tc.wireHash, crypto.Keccak256Hash(wire).Hex())
		var decoded Receipt
		require.NoError(t, decoded.UnmarshalBinary(wire))
		require.Equal(t, tc.nonce, decoded.DepositNonce)
		require.Nil(t, decoded.TokenRatio)
		rs := ReceiptTrie{&decoded.Receipt}
		var leaf bytes.Buffer
		rs.EncodeIndex(0, &leaf)
		require.Equal(t, leafHash, crypto.Keccak256Hash(leaf.Bytes()).Hex())
		require.Equal(t, root, types.DeriveSha(rs, trie.NewStackTrie(nil)).Hex())
	}
}

func TestReceiptJSON(t *testing.T) {
	base := types.Receipt{Type: DepositTxType, Status: 1, Logs: []*types.Log{}, TxHash: common.Hash{1}}
	raw, err := json.Marshal(&base)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	for k, v := range map[string]string{
		"depositNonce": "0x0", "tokenRatio": "0xfa0", "l1GasPrice": "0x1",
		"l1BlobBaseFee": "0x2", "l1GasUsed": "0x3", "l1Fee": "0x4", "l1FeeScalar": "1.25",
		"l1BaseFeeScalar": "0x5", "l1BlobBaseFeeScalar": "0x6", "operatorFeeScalar": "0x7",
		"operatorFeeConstant": "0x8", "daFootprintGasScalar": "0x9",
	} {
		fields[k] = v
	}
	input, err := json.Marshal(fields)
	require.NoError(t, err)
	var r Receipt
	require.NoError(t, json.Unmarshal(input, &r))
	require.Equal(t, uint64(0), *r.DepositNonce)
	require.Equal(t, big.NewInt(4000), r.TokenRatio)
	require.Equal(t, uint64(9), *r.DAFootprintGasScalar)
	got, err := json.Marshal(&r)
	require.NoError(t, err)
	require.JSONEq(t, string(input), string(got))
	r.TokenRatio = nil
	got, err = json.Marshal(&r)
	require.NoError(t, err)
	require.NotContains(t, string(got), "tokenRatio")
	require.NoError(t, json.Unmarshal(raw, &r))
	require.Nil(t, r.DepositNonce)
	require.Nil(t, r.OperatorFeeConstant)
	got, err = json.Marshal(&r)
	require.NoError(t, err)
	require.JSONEq(t, string(raw), string(got))
	fields["tokenRatio"] = "0xgg"
	bad, err := json.Marshal(fields)
	require.NoError(t, err)
	require.Error(t, json.Unmarshal(bad, &r))
}

func TestReceiptEnvelope(t *testing.T) {
	zero := uint64(0)
	for _, typ := range []byte{types.LegacyTxType, types.AccessListTxType, types.DynamicFeeTxType, types.BlobTxType, types.SetCodeTxType, DepositTxType} {
		r := &Receipt{Receipt: types.Receipt{
			Type: typ, CumulativeGasUsed: 123, Logs: []*types.Log{{Address: common.Address{5}, Data: []byte{0xab}}},
		}}
		if typ == DepositTxType {
			r.DepositNonce = &zero
		}
		raw, err := r.MarshalBinary()
		require.NoError(t, err)
		if typ != DepositTxType {
			want, err := r.Receipt.MarshalBinary()
			require.NoError(t, err)
			require.Equal(t, want, raw)
			var leaf bytes.Buffer
			ReceiptTrie{&r.Receipt}.EncodeIndex(0, &leaf)
			require.Equal(t, want, leaf.Bytes())
		}
		wrapped, err := rlp.EncodeToBytes(r)
		require.NoError(t, err)
		var got Receipt
		require.NoError(t, rlp.DecodeBytes(wrapped, &got))
		require.Equal(t, r.DepositNonce, got.DepositNonce)
		again, err := got.MarshalBinary()
		require.NoError(t, err)
		require.Equal(t, raw, again)
	}
}

func TestRejectInvalidReceipt(t *testing.T) {
	var r Receipt
	for _, raw := range [][]byte{nil, {DepositTxType}, {DepositTxType, 0xc0}, {0x7f, 0xc0}} {
		require.Error(t, r.UnmarshalBinary(raw))
	}
	for _, fields := range [][]any{
		{uint64(2), uint64(1), types.Bloom{}, []*types.Log{}},
		{uint64(1), uint64(1), types.Bloom{}, []*types.Log{}, uint64(1), uint64(1)},
	} {
		raw, err := rlp.EncodeToBytes(fields)
		require.NoError(t, err)
		require.Error(t, r.UnmarshalBinary(append([]byte{DepositTxType}, raw...)))
	}
}
