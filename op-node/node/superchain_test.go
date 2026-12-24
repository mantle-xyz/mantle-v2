package node

import (
	"slices"
	"testing"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-node/node/runcfg"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testutils"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"
)

func TestProtocolVersionReload(t *testing.T) {
	ctx := t.Context()
	l1 := new(testutils.MockEthClient)
	cfg := &rollup.Config{L1SystemConfigAddress: common.Address{1}}
	n := &OpNode{log: log.New(), rollupHalt: "major"}
	n.runCfg = runcfg.NewRuntimeConfig(n.log, l1, cfg)
	load := func(block byte, required, recommended opparams.ProtocolVersion) {
		t.Helper()
		ref := eth.L1BlockRef{Number: uint64(block), Hash: common.Hash{block}}
		l1.ExpectReadStorageAt(ctx, cfg.L1SystemConfigAddress, runcfg.UnsafeBlockSignerAddressSystemConfigStorageSlot, ref.Hash, common.Hash{}, nil)
		if addr := cfg.ProtocolVersionsAddress; addr != (common.Address{}) {
			l1.ExpectReadStorageAt(ctx, addr, runcfg.RequiredProtocolVersionStorageSlot, ref.Hash, common.Hash(required), nil)
			l1.ExpectReadStorageAt(ctx, addr, runcfg.RecommendedProtocolVersionStorageSlot, ref.Hash, common.Hash(recommended), nil)
		}
		require.NoError(t, n.runCfg.Load(ctx, ref))
		require.Equal(t, required, n.runCfg.RequiredProtocolVersion())
		require.Equal(t, recommended, n.runCfg.RecommendedProtocolVersion())
	}

	// Mantle devnets omit the optional ProtocolVersions contract.
	load(1, opparams.ProtocolVersion{}, opparams.ProtocolVersion{})
	require.NoError(t, n.handleProtocolVersionsUpdate(ctx))

	cfg.ProtocolVersionsAddress = common.Address{2}
	_, build, major, _, _, _ := rollup.OPStackSupport.Parse()
	next := opparams.ProtocolVersionV0{Build: build, Major: major + 1}.Encode()
	load(2, rollup.OPStackSupport, next)
	require.NoError(t, n.haltMaybe(), "a recommendation alone must not halt the verifier")
	load(3, next, next)
	require.ErrorIs(t, n.haltMaybe(), errNodeHalt)
	l1.AssertExpectations(t)
}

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
