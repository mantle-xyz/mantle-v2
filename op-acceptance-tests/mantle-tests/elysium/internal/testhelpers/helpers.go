package testhelpers

import (
	"github.com/ethereum-optimism/optimism/op-chain-ops/devkeys"
	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/dsl"
	"github.com/ethereum-optimism/optimism/op-devstack/presets"
	"github.com/ethereum-optimism/optimism/op-devstack/stack/match"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

// FundL1MNT credits an L1 EOA with Mantle's L1 MNT token before an L1->L2 bridge flow.
func FundL1MNT(t devtest.T, sys *presets.MantleMinimal, to *dsl.EOA, amount eth.ETH) {
	if amount == eth.ZeroWei {
		return
	}
	holderPriv := sys.L2Chain.Escape().Keys().Secret(devkeys.L1MNTFaucet)
	holder := dsl.NewKey(t, holderPriv).User(sys.L1EL)
	sys.FunderL1.FundAtLeast(holder, eth.OneTenthEther)

	l1MNTAddr := sys.L2Chain.Escape().Deployment().L1MNTAddr()
	mntFunder := dsl.NewMNTFunder(t, l1MNTAddr, holder)
	mntFunder.FundAtLeast(to, amount)
	to.WaitForTokenBalance(l1MNTAddr, amount)
}

// WaitForGlamsterdamL1 checks that the first observed block at or after the
// activation time carries Amsterdam fields before testing L2 behavior.
func WaitForGlamsterdamL1(t devtest.T, l1EL *dsl.L1ELNode, amsterdamTime uint64) eth.BlockRef {
	l1Ref := l1EL.WaitForTime(amsterdamTime)
	RequireGlamsterdamL1Control(t, l1EL, l1Ref)
	return l1Ref
}

// RequireGlamsterdamL1Control requires an at-or-after-AmsterdamTime L1 block to carry the
// Amsterdam header fields, so that L2-side nil-checks on the same fields mean something.
func RequireGlamsterdamL1Control(t devtest.T, l1EL *dsl.L1ELNode, l1Ref eth.BlockRef) {
	require := t.Require()

	l1Info, err := l1EL.Escape().EthClient().InfoByHash(t.Ctx(), l1Ref.Hash)
	require.NoErrorf(err, "read the L1 block %d that crossed AmsterdamTime", l1Ref.Number)
	l1Header := l1Info.Header()

	require.NotNilf(l1Header.BlockAccessListHash,
		"L1 block %d at or after Amsterdam activation is missing BlockAccessListHash",
		l1Ref.Number)
	require.NotNilf(l1Header.SlotNumber,
		"L1 block %d at or after Amsterdam activation is missing SlotNumber",
		l1Ref.Number)
}

// L1SecondsPerSlot reads SECONDS_PER_SLOT from the L1 beacon's /eth/v1/config/spec.
//
// It is the one timing value the sysgo L1 CL genuinely declares: fakebeacon serves that key and
// no other, because eth.ReducedConfigData models exactly that field. Cases whose calibration is
// expressed in seconds but whose property is about slots should bridge the two with this rather
// than hardcoding the harness's block time, so that a change to the L1 block time surfaces as a
// failed assertion instead of a silently mis-calibrated test.
func L1SecondsPerSlot(t devtest.T, sys *presets.MantleMinimal) uint64 {
	require := t.Require()
	cl := sys.L1Network.Escape().L1CLNode(match.FirstL1CL)
	cfg, err := cl.BeaconClient().ConfigSpec(t.Ctx())
	require.NoError(err, "L1 beacon must serve /eth/v1/config/spec")
	secondsPerSlot := uint64(cfg.Data.SecondsPerSlot)
	require.Greater(secondsPerSlot, uint64(0), "SECONDS_PER_SLOT must be usable (>0)")
	return secondsPerSlot
}
