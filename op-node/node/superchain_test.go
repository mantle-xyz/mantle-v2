package node

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
)

func TestHaltMaybe(t *testing.T) {
	haltTest := func(opt string, halts ...opparams.ProtocolVersionComparison) {
		t.Run(opt, func(t *testing.T) {
			for _, h := range []opparams.ProtocolVersionComparison{
				opparams.AheadMajor,
				opparams.OutdatedMajor,
				opparams.AheadMinor,
				opparams.OutdatedMinor,
				opparams.AheadPatch,
				opparams.OutdatedPatch,
				opparams.AheadPrerelease,
				opparams.OutdatedPrerelease,
				opparams.Matching,
				opparams.DiffVersionType,
				opparams.DiffBuild,
				opparams.EmptyVersion,
				opparams.InvalidVersion,
			} {
				expectedHalt := slices.Contains(halts, h)
				gotHalt := haltMaybe(opt, h)
				require.Equal(t, expectedHalt, gotHalt, "%s %d", opt, h)
			}
		})
	}
	haltTest("")
	haltTest("major", opparams.OutdatedMajor)
	haltTest("minor", opparams.OutdatedMajor, opparams.OutdatedMinor)
	haltTest("patch", opparams.OutdatedMajor, opparams.OutdatedMinor, opparams.OutdatedPatch)
}
