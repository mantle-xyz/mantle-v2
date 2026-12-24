package safeheaddb_elsync

import (
	"testing"

	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/dsl"
	"github.com/ethereum-optimism/optimism/op-devstack/presets"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-supervisor/supervisor/types"
)

func TestTruncateDatabaseOnELResync(gt *testing.T) {
	t := devtest.SerialT(gt)
	sys := presets.NewSingleChainMultiNode(t)

	dsl.CheckAll(t,
		sys.L2CL.AdvancedFn(types.LocalSafe, 1, 30),
		sys.L2CLB.AdvancedFn(types.LocalSafe, 1, 30))

	sys.L2CLB.Matched(sys.L2CL, types.LocalSafe, 30)
	sys.L2CLB.VerifySafeHeadDatabaseMatches(sys.L2CL)

	// Reth persists its database across restarts. Reset only the EL to genesis.
	sys.L2CLB.Stop()
	sys.L2ELB.Stop()
	sys.L2ELB.Wipe()

	sys.L2CL.Advanced(types.LocalSafe, 3, 30)

	sys.L2ELB.Start()
	sys.L2CLB.Start()
	sys.L2ELB.PeerWith(sys.L2EL)

	sys.L2CLB.Matched(sys.L2CL, types.LocalSafe, 30)
	sys.L2CLB.Advanced(types.LocalSafe, 1, 30) // At least one safe head db update after resync

	sys.L2CLB.VerifySafeHeadDatabaseMatches(sys.L2CL)
}

// TestTruncateDatabaseOnCLRestartWithReth verifies that on reth, restarting only the CL while
// the EL retains chain data still triggers EL sync (because SupportsPostFinalizationELSync=true),
// truncates the safe head DB, and then correctly rebuilds it to match the sequencer.
func TestTruncateDatabaseOnCLRestartWithReth(gt *testing.T) {
	t := devtest.SerialT(gt)

	sys := presets.NewSingleChainMultiNode(t)

	dsl.CheckAll(t,
		sys.L2CL.AdvancedFn(types.LocalSafe, 1, 30),
		sys.L2CLB.AdvancedFn(types.LocalSafe, 1, 30))
	sys.L2CLB.Matched(sys.L2CL, types.LocalSafe, 30)
	sys.L2CLB.VerifySafeHeadDatabaseMatches(sys.L2CL)

	// Restart only the CL. The EL keeps its data, but reth's SupportsPostFinalizationELSync=true
	// causes op-node to enter EL sync anyway, truncating the safe head DB.
	sys.L2CLB.Stop()

	sys.L2CL.Advanced(types.LocalSafe, 3, 30)

	sys.L2CLB.Start()

	// Verify the system recovers: verifier catches up and safe head DB is rebuilt correctly.
	sys.L2CLB.Matched(sys.L2CL, types.LocalSafe, 30)
	sys.L2CLB.Advanced(types.LocalSafe, 1, 30)

	sys.L2CLB.VerifySafeHeadDatabaseMatches(sys.L2CL)
}

// TestSequencerELRestartWithReth restarts the execution process with its data
// intact. The rollup node stays up and must resume sequencing on the same chain.
func TestSequencerELRestartWithReth(gt *testing.T) {
	t := devtest.SerialT(gt)
	sys := presets.NewSingleChainMultiNode(t)
	// FakePoS finalizes 20 L1 blocks behind the tip (6 seconds per block).
	sys.L2CL.Reached(types.Finalized, 1, 120)
	last := sys.L2CL.StopSequencer()
	before := sys.L2CL.SyncStatus()
	t.Require().Equal(last, before.UnsafeL2.Hash)
	t.Require().NotZero(before.FinalizedL2.Number)

	sys.L2EL.Stop()
	sys.L2EL.Start()
	t.Require().Equal(before.UnsafeL2, sys.L2EL.BlockRefByLabel(eth.Unsafe))
	t.Require().Equal(before.FinalizedL2, sys.L2EL.BlockRefByNumber(before.FinalizedL2.Number))
	t.Require().Equal(before.SafeL2, sys.L2EL.BlockRefByNumber(before.SafeL2.Number))

	sys.L2CL.StartSequencer()
	sys.L2CL.AdvancedUnsafe(1, 30)
	sys.L2CL.Reached(types.LocalSafe, before.UnsafeL2.Number+1, 45)
	sys.L2EL.Reached(eth.Safe, before.UnsafeL2.Number+1, 15)
	sys.L2EL.Reached(eth.Finalized, before.FinalizedL2.Number, 15)
	t.Require().Equal(before.UnsafeL2, sys.L2EL.BlockRefByNumber(before.UnsafeL2.Number))
}
