package txplan

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

func TestPlannedTx_Defaults(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)

	ptx := NewPlannedTx(WithPrivateKey(key), WithValue(eth.WeiU64(123)))
	t.Log("tx", ptx.Signed.String())

	block := types.NewBlockWithHeader(&types.Header{BaseFee: big.NewInt(7e9)})
	blockInfo := eth.BlockToInfo(block)
	ptx.AgainstBlock.Set(blockInfo)

	expectedAddr := crypto.PubkeyToAddress(key.PublicKey)
	signer := types.LatestSignerForChainID(big.NewInt(1))
	{
		tx, err := ptx.Signed.Eval(context.Background())
		require.NoError(t, err)

		sender, err := signer.Sender(tx)
		require.NoError(t, err)
		require.Equal(t, expectedAddr, sender)

		require.Equal(t, big.NewInt(123), tx.Value())
	}

	// Get a new signed tx
	ptx.Value.Set(big.NewInt(42))
	{
		tx, err := ptx.Signed.Eval(context.Background())
		require.NoError(t, err)

		sender, err := signer.Sender(tx)
		require.NoError(t, err)
		require.Equal(t, expectedAddr, sender)

		require.Equal(t, big.NewInt(42), tx.Value())
	}
}

func TestPlannedTxRejectsDeposit(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	tx := NewPlannedTx(WithPrivateKey(key), WithType(optypes.DepositTxType))
	tx.AgainstBlock.Set(eth.BlockToInfo(types.NewBlockWithHeader(&types.Header{BaseFee: big.NewInt(1)})))
	_, err = tx.Unsigned.Eval(t.Context())
	require.ErrorContains(t, err, "deposit tx not supported")
}
