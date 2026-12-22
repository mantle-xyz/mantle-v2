package signer

import (
	"context"
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

type transactionSigner struct {
	key        *ecdsa.PrivateKey
	changeType bool
	changeHash bool
}

func (s *transactionSigner) SignTransaction(args TransactionArgs) (hexutil.Bytes, error) {
	if err := args.Check(); err != nil {
		return nil, err
	}
	if s.changeType {
		args.BlobVersionedHashes = nil
		args.BlobFeeCap = nil
	}
	if s.changeHash {
		args.BlobVersionedHashes[0][1] ^= 1
	}
	data, err := args.ToTransactionData()
	if err != nil {
		return nil, err
	}
	tx, err := types.SignNewTx(s.key, types.LatestSignerForChainID(big.NewInt(1)), data)
	if err != nil {
		return nil, err
	}
	return tx.MarshalBinary()
}

func TestSignTransactionSidecar(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	chainID := big.NewInt(1)
	to := common.Address{1}
	sidecar := &types.BlobTxSidecar{
		Blobs:       []kzg4844.Blob{{1}},
		Commitments: []kzg4844.Commitment{{2}},
		Proofs:      []kzg4844.Proof{{3}},
	}
	blob := types.NewTx(&types.BlobTx{
		ChainID: uint256.NewInt(1), To: to, Gas: 21000,
		GasFeeCap: uint256.NewInt(2), GasTipCap: uint256.NewInt(1),
		BlobFeeCap: uint256.NewInt(3), BlobHashes: sidecar.BlobHashes(), Sidecar: sidecar,
	})
	plain := types.NewTx(&types.DynamicFeeTx{
		ChainID: chainID, To: &to, Gas: 21000, GasFeeCap: big.NewInt(2), GasTipCap: big.NewInt(1),
	})
	for _, tc := range []struct {
		name                   string
		tx                     *types.Transaction
		changeType, changeHash bool
		wantErr                string
	}{
		{"reattach", blob, false, false, ""},
		{"without sidecar", blob.WithoutBlobTxSidecar(), false, false, ""},
		{"ordinary transaction", plain, false, false, ""},
		{"wrong transaction type", blob, true, false, "expected signed blob transaction"},
		{"wrong commitment", blob, false, true, "does not match blob sidecar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := rpc.NewServer()
			t.Cleanup(srv.Stop)
			require.NoError(t, srv.RegisterName("eth", &transactionSigner{key: key, changeType: tc.changeType, changeHash: tc.changeHash}))
			client := &SignerClient{client: rpc.DialInProc(srv)}
			t.Cleanup(client.Close)
			got, err := client.SignTransaction(context.Background(), chainID, from, tc.tx)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			signer := types.LatestSignerForChainID(chainID)
			expected, err := types.SignTx(tc.tx, signer, key)
			require.NoError(t, err)
			require.Equal(t, expected.Hash(), got.Hash())
			require.Equal(t, tc.tx.BlobTxSidecar(), got.BlobTxSidecar())
			sender, err := types.Sender(signer, got)
			require.NoError(t, err)
			require.Equal(t, from, sender)
		})
	}
}
