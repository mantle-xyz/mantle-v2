package proofs

import (
	actionsHelpers "github.com/ethereum-optimism/optimism/op-e2e/actions/helpers"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
	"github.com/stretchr/testify/require"
)

type arsiaExpectations struct {
	preArsia, arsia expectations
}

func (h arsiaExpectations) RequireExpectedProgressAndLogs(t actionsHelpers.StatefulTesting, actualSafeHead eth.L2BlockRef, isArsia bool, engine *actionsHelpers.L2Engine, logs *testlog.CapturingHandler) {
	t.Helper()

	var exp expectations
	if isArsia {
		exp = h.arsia
	} else {
		exp = h.preArsia
	}

	require.Equal(t, exp.safeHead, actualSafeHead.Number, "safe head: wrong number")
	expectedHash := engine.HeaderByNumber(t, exp.safeHead).Hash()
	require.Equal(t, expectedHash, actualSafeHead.Hash, "safe head: wrong hash")

	for _, l := range exp.logs {
		t.Helper()
		recs := logs.FindLogs(testlog.NewMessageContainsFilter(l.filter), testlog.NewAttributesFilter("role", l.role))
		require.Len(t, recs, l.num, "searching for %d instances of %q in logs from role %s", l.num, l.filter, l.role)
	}
}
