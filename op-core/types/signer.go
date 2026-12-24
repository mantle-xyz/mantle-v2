package types

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// NewIsthmusSigner signs L2 user transactions, including EIP-7702. L2 does
// not accept blob transactions. Deposits have their own unsigned encoding.
func NewIsthmusSigner(chainID *big.Int) types.Signer {
	return isthmusSigner{types.NewPragueSigner(chainID)}
}

type isthmusSigner struct{ types.Signer }

// Equal must distinguish L1 and L2 signers even on the same chain ID.
// Otherwise types.Sender could reuse a cached Prague sender for a blob.
func (s isthmusSigner) Equal(other types.Signer) bool {
	o, ok := other.(isthmusSigner)
	return ok && s.Signer.Equal(o.Signer)
}

func (s isthmusSigner) Sender(tx *types.Transaction) (common.Address, error) {
	if tx.Type() == types.BlobTxType {
		return common.Address{}, types.ErrTxTypeNotSupported
	}
	return s.Signer.Sender(tx)
}

func (s isthmusSigner) SignatureValues(tx *types.Transaction, sig []byte) (*big.Int, *big.Int, *big.Int, error) {
	if tx.Type() == types.BlobTxType {
		return nil, nil, nil, types.ErrTxTypeNotSupported
	}
	return s.Signer.SignatureValues(tx, sig)
}
