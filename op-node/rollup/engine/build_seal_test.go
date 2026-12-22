package engine

import (
	"testing"

	"github.com/stretchr/testify/require"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

func TestSanityCheckPayloadDepositPrefix(t *testing.T) {
	deposit := eth.Data{optypes.DepositTxType}
	user := eth.Data{2}
	check := func(txs ...eth.Data) error { return sanityCheckPayload(&eth.ExecutionPayload{Transactions: txs}) }
	require.NoError(t, check(deposit, deposit, user))
	require.Error(t, check(nil))
	require.Error(t, check(user))
	require.Error(t, check(deposit, nil))
	require.Error(t, check(deposit, user, deposit))
}
