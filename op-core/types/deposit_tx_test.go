package types

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"
)

// These Mantle deposit hashes are shared with the op-alloy test vectors.
// The first nine RLP fields include EthValue even when EthTxValue is absent.
func TestDepositTxVectors(t *testing.T) {
	const fields = "a00000000000000000000000000000000000000000000000000000000000000000" +
		"940000000000000000000000000000000000000000808001825208800280"
	for _, tc := range []struct {
		name     string
		transfer *big.Int
		wire     string
		hash     string
	}{
		{"absent", nil, "0x7ef83f" + fields, "0x40b726ad09f0fe3f1045bdc6f8923448ece54d8c622167555519eeace047e665"},
		{"present", big.NewInt(3), "0x7ef840" + fields + "03", "0xe64678cb2a9e5030e9092fee676989deea7cb082999e9946b7d09064ea0e7463"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &DepositTx{Value: big.NewInt(1), Gas: 21000, EthValue: big.NewInt(2), EthTxValue: tc.transfer}
			raw, err := tx.MarshalBinary()
			require.NoError(t, err)
			require.Equal(t, tc.wire, hexutil.Encode(raw))
			require.Equal(t, common.HexToHash(tc.hash), tx.Hash())
			require.True(t, IsDepositTxBytes(raw))

			got, err := UnmarshalDepositTx(raw)
			require.NoError(t, err)
			require.Nil(t, got.To)
			require.Equal(t, tx.EthValue, got.EthValue)
			require.Equal(t, tx.EthTxValue, got.EthTxValue)
			require.Equal(t, tx.Hash(), got.Hash())
		})
	}
}

func TestDepositTxExplicitZero(t *testing.T) {
	tx := &DepositTx{
		SourceHash: common.Hash{1}, From: common.Address{2}, To: &common.Address{},
		Mint: big.NewInt(42), Value: big.NewInt(5), Gas: 150_000_000,
		IsSystemTransaction: true, Data: []byte{0xde, 0xad}, EthValue: big.NewInt(0),
	}
	withoutTransfer := tx.Hash()
	tx.EthTxValue = big.NewInt(0)
	require.NotEqual(t, withoutTransfer, tx.Hash())
	raw, err := tx.MarshalBinary()
	require.NoError(t, err)
	got, err := UnmarshalDepositTx(raw)
	require.NoError(t, err)
	require.Equal(t, tx, got)
}

func TestInvalidDepositTx(t *testing.T) {
	require.False(t, IsDepositTxBytes(nil))
	require.False(t, IsDepositTxBytes([]byte{2}))
	_, err := (&DepositTx{EthTxValue: big.NewInt(-1)}).MarshalBinary()
	require.Error(t, err)
	raw, err := (&DepositTx{}).MarshalBinary()
	require.NoError(t, err)
	// Drop the empty EthValue field and adjust the list length. A standard
	// eight-field OP deposit must not be accepted as a Mantle deposit.
	short := append([]byte(nil), raw[:len(raw)-1]...)
	short[2]--
	for name, input := range map[string][]byte{
		"empty":         nil,
		"prefix only":   {DepositTxType},
		"other type":    append([]byte{2}, raw[1:]...),
		"truncated":     raw[:len(raw)-1],
		"missing field": short,
		"trailing data": append(raw, 0),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := UnmarshalDepositTx(input)
			require.Error(t, err)
		})
	}
}
