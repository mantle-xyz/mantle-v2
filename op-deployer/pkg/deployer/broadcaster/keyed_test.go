package broadcaster

import (
	"context"
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/log"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-service/txmgr"
)

type deploymentManager struct {
	txmgr.TxManager
	sent   []txmgr.TxCandidate
	fail   error
	revert bool
}

func (m *deploymentManager) From() common.Address { return common.Address{1} }
func (m *deploymentManager) Send(_ context.Context, tx txmgr.TxCandidate) (*types.Receipt, error) {
	m.sent = append(m.sent, tx)
	receipt := &types.Receipt{Status: types.ReceiptStatusSuccessful, TxHash: common.Hash{byte(len(m.sent))}}
	if len(m.sent) == 2 {
		if m.fail != nil {
			return nil, m.fail
		}
		if m.revert {
			receipt.Status = types.ReceiptStatusFailed
		}
	}
	return receipt, nil
}

func TestKeyedBroadcasterDeploymentOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fail   error
		revert bool
	}{
		{"success", nil, false}, {"send error", errors.New("estimate failed"), false}, {"revert", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := &deploymentManager{fail: tc.fail, revert: tc.revert}
			b := &KeyedBroadcaster{mgr: mgr, lgr: log.New()}
			addr := common.Address{2}
			salt := common.Hash{3}
			for _, tx := range []Broadcast{
				{From: mgr.From(), Type: BroadcastCreate, Input: []byte{1}, Value: (*hexutil.U256)(uint256.NewInt(7))},
				{From: mgr.From(), Type: BroadcastCall, To: addr, Input: []byte{2}, Nonce: 1, Value: (*hexutil.U256)(uint256.NewInt(8))},
				{From: mgr.From(), Type: BroadcastCreate2, Salt: salt, Input: []byte{3}, Nonce: 2, Value: (*hexutil.U256)(uint256.NewInt(9))},
			} {
				b.Hook(tx)
			}
			results, err := b.Broadcast(t.Context())
			require.Len(t, mgr.sent, len(results))
			if tc.fail != nil || tc.revert {
				require.Error(t, err)
				require.Len(t, results, 2)
				require.ErrorIs(t, results[1].Err, err)
				if tc.fail != nil {
					require.ErrorIs(t, err, tc.fail)
				} else {
					require.Equal(t, common.Hash{2}, results[1].TxHash)
				}
			} else {
				require.NoError(t, err)
				require.Len(t, results, 3)
				require.Equal(t, &DeterministicDeployerAddress, mgr.sent[2].To)
				require.Equal(t, append(salt[:], 3), mgr.sent[2].TxData)
			}
			require.Nil(t, mgr.sent[0].To)
			require.Equal(t, &addr, mgr.sent[1].To)
			for i, tx := range mgr.sent {
				require.Zero(t, tx.GasLimit)
				require.Equal(t, (*uint256.Int)(results[i].Broadcast.Value).ToBig(), tx.Value)
			}
			again, err := b.Broadcast(t.Context())
			require.NoError(t, err)
			require.Empty(t, again)
		})
	}
}
