package txplan

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"github.com/stretchr/testify/require"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/retry"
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

func TestBlobFeeCapRejectsInvalidHeader(t *testing.T) {
	for _, tc := range []struct {
		excess  *uint64
		wantErr string
	}{
		{nil, "before Cancun"},
		{new(uint64), "no active blob schedule"},
	} {
		tx := NewPlannedTx(WithBlobs(nil, params.MainnetChainConfig))
		tx.AgainstBlock.Set(eth.HeaderBlockInfo(&types.Header{ExcessBlobGas: tc.excess}))
		_, err := tx.BlobFeeCap.Eval(t.Context())
		require.ErrorContains(t, err, tc.wantErr)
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

type stubReceiptGetter map[common.Hash]*optypes.Receipt

func (s stubReceiptGetter) TransactionReceipt(_ context.Context, txHash common.Hash) (*optypes.Receipt, error) {
	if r, ok := s[txHash]; ok {
		return r, nil
	}
	return nil, ethereum.NotFound
}

// TestIncludedKeepsOPReceiptFields checks that Included is the receipt the ReceiptGetter returns,
// so a caller can read the L1 and operator fees without fetching the receipt again.
func TestIncludedKeepsOPReceiptFields(t *testing.T) {
	tx := types.NewTx(&types.DynamicFeeTx{Nonce: 1})
	scalar, constant := uint64(5), uint64(6)
	want := &optypes.Receipt{
		TokenRatio:          big.NewInt(4000),
		Receipt:             types.Receipt{TxHash: tx.Hash(), Status: types.ReceiptStatusSuccessful},
		L1Fee:               big.NewInt(1234),
		OperatorFeeScalar:   &scalar,
		OperatorFeeConstant: &constant,
	}
	cl := stubReceiptGetter{tx.Hash(): want}

	for name, opt := range map[string]Option{
		"WithAssumedInclusion": WithAssumedInclusion(cl),
		"WithRetryInclusion":   WithRetryInclusion(cl, 1, &retry.FixedStrategy{}),
	} {
		t.Run(name, func(t *testing.T) {
			ptx := NewPlannedTx(opt)
			ptx.Signed.Set(tx)
			ptx.Submitted.Set(struct{}{})

			got, err := ptx.Included.Eval(context.Background())
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}
