package types

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

func TestIsthmusSigner(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	id := big.NewInt(5000)
	l1, l2 := types.NewPragueSigner(id), NewIsthmusSigner(id)
	require.True(t, l2.Equal(NewIsthmusSigner(id)))
	require.False(t, l2.Equal(NewIsthmusSigner(big.NewInt(5003))))
	require.False(t, l2.Equal(l1))
	require.False(t, l1.Equal(l2))
	for _, data := range []types.TxData{
		&types.LegacyTx{}, &types.AccessListTx{ChainID: id}, &types.DynamicFeeTx{ChainID: id},
		&types.SetCodeTx{ChainID: uint256.MustFromBig(id)},
	} {
		tx, err := types.SignNewTx(key, l2, data)
		require.NoError(t, err)
		want, err := types.SignNewTx(key, l1, data)
		require.NoError(t, err)
		require.Equal(t, want.Hash(), tx.Hash())
		from, err := types.Sender(l2, tx)
		require.NoError(t, err)
		require.Equal(t, crypto.PubkeyToAddress(key.PublicKey), from)
	}
	blob := &types.BlobTx{ChainID: uint256.MustFromBig(id)}
	_, err = types.SignNewTx(key, l2, blob)
	require.ErrorIs(t, err, types.ErrTxTypeNotSupported)
	tx, err := types.SignNewTx(key, l1, blob)
	require.NoError(t, err)
	_, err = types.Sender(l1, tx)
	require.NoError(t, err)
	_, err = types.Sender(l2, tx)
	require.ErrorIs(t, err, types.ErrTxTypeNotSupported)
}
