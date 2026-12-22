package base

import (
	"testing"
	"time"

	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/presets"
	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	"github.com/stretchr/testify/require"
)

// Smoke: ensure the L2 CL head advances over time in a fresh Mantle minimal devnet.
func TestCLAdvance(gt *testing.T) {
	t := devtest.ParallelT(gt)
	sys := presets.NewMantleMinimal(t)
	tracer := t.Tracer()
	ctx := t.Ctx()

	blockTime := sys.L2Chain.Escape().RollupConfig().BlockTime
	waitTime := time.Duration(blockTime+1) * time.Second

	num := sys.L2CL.SyncStatus().UnsafeL2.Number
	new_num := num
	require.Eventually(t, func() bool {
		ctx, span := tracer.Start(ctx, "check head")
		defer span.End()

		new_num, num = sys.L2CL.SyncStatus().UnsafeL2.Number, new_num
		oplog.WithContext(t.Logger(), ctx).Info("unsafe head", "number", new_num)
		return new_num > num
	}, 30*time.Second, waitTime)
}
