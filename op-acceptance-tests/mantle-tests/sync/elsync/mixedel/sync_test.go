package mixedel

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ethereum-optimism/optimism/op-acceptance-tests/mantle-tests/sync/elsync/reorg"
	"github.com/ethereum-optimism/optimism/op-devstack/compat"
	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/dsl"
	"github.com/ethereum-optimism/optimism/op-devstack/presets"
	"github.com/ethereum-optimism/optimism/op-devstack/stack"
	"github.com/ethereum-optimism/optimism/op-devstack/stack/match"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/wait"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

func TestMain(m *testing.M) {
	presets.DoMain(m, presets.WithCompatibleTypes(compat.SysGo), presets.WithMantleMixedEL(), presets.WithNoDiscovery())
}

func TestMixedELSafeChainAndReorg(gt *testing.T) {
	t := devtest.SerialT(gt)
	sys := presets.NewMantleMixedEL(t)
	require := t.Require()
	// FakePoS can replace blocks it built itself. Leave genesis behind, take over
	// production, and wait for L2 to use a manually built origin before sending the transfer.
	sys.L1EL.WaitForBlockNumber(2)
	l1CL := sys.L1Network.Escape().L1CLNode(match.FirstL1CL)
	sys.ControlPlane.FakePoSState(l1CL.ID(), stack.Stop)
	lastAutomatic := sys.L1EL.BlockRefByLabel(eth.Unsafe)
	driveL1Until(t, sys, "first manually built L2 origin", func() bool {
		return sys.L2EL.BlockRefByLabel(eth.Unsafe).L1Origin.Number > lastAutomatic.Number
	})

	// A real user transaction gives the pre-reorg window a state change and a receipt to check.
	alice := sys.FunderL2.NewFundedEOA(eth.OneTenthEther)
	bob := sys.Wallet.NewEOA(sys.L2EL)
	receipt := alice.Transfer(bob.Address(), eth.OneHundredthEther).Included.Value()
	require.Equal(uint64(types.ReceiptStatusSuccessful), receipt.Status)
	height := receipt.BlockNumber.Uint64()
	require.Positive(height)
	driveL1Until(t, sys, "transfer window safe on candidate", func() bool {
		return sys.L2EL.BlockRefByLabel(eth.Safe).Number >= height+1
	})
	checkSafeWindow(t, sys, height-1, height+1)
	old := sys.L2EL.BlockRefByNumber(height)
	require.Equal(receipt.BlockHash, old.Hash, "transfer must be in the old safe chain")
	for _, node := range []*dsl.L2ELNode{sys.L2ELB, sys.L2ELC} {
		got, err := node.Escape().EthClient().TransactionReceipt(t.Ctx(), receipt.TxHash)
		require.NoErrorf(err, "%s receipt at height %d", node, height)
		require.Equal(receipt.BlockHash, got.BlockHash, "%s transfer block", node)
		require.Equal(receipt.Status, got.Status, "%s transfer status", node)
	}

	require.Greater(old.L1Origin.Number, lastAutomatic.Number, "transfer must use a manually built origin")
	require.Greater(old.L1Origin.Number-1, sys.L1EL.BlockRefByLabel(eth.Finalized).Number, "fork parent must be above L1 finality")
	sys.L2CLB.Stop()
	reorg.ReplaceL1Origin(t, sys.L1EL, sys.TestSequencer, old.L1Origin)
	sys.ControlPlane.FakePoSState(l1CL.ID(), stack.Start)

	waitForSafeReplacement(t, sys.L2EL, old)
	require.Equal(old.Hash, sys.L2ELB.BlockRefByNumber(height).Hash, "stopped geth verifier must still have the old chain")
	sys.L2CLB.Start()
	waitForSafeReplacement(t, sys.L2ELB, old)
	waitForSafeReplacement(t, sys.L2ELC, old)
	// Pick a new safe target after all three have discarded the old block.
	end := sys.L2EL.BlockRefByLabel(eth.Safe).Number + 1
	checkSafeWindow(t, sys, height, end)
}

// Keep enough L1 blocks ahead for the sequencer's two confirmations, without
// moving finality far ahead of the L2 block this test is going to replace.
func driveL1Until(t devtest.T, sys *presets.MantleMixedEL, target string, done func() bool) {
	ctx, cancel := context.WithTimeout(t.Ctx(), 2*time.Minute)
	defer cancel()
	err := wait.For(ctx, time.Second, func() (bool, error) {
		if done() {
			return true, nil
		}
		if sys.L1EL.BlockRefByLabel(eth.Unsafe).Number <= sys.L2EL.BlockRefByLabel(eth.Unsafe).L1Origin.Number+2 {
			sys.TestSequencer.SequenceBlock(t, sys.L1Network.ChainID(), common.Hash{})
		}
		return false, nil
	})
	t.Require().NoErrorf(err, "driving L1 until %s", target)
}

func waitForSafeReplacement(t devtest.T, node *dsl.L2ELNode, old eth.L2BlockRef) {
	ctx, cancel := context.WithTimeout(t.Ctx(), 2*time.Minute)
	defer cancel()
	client := node.Escape().EthClient()
	err := wait.For(ctx, time.Second, func() (bool, error) {
		safe, err := client.InfoByLabel(ctx, eth.Safe)
		if err != nil || safe.NumberU64() < old.Number {
			return false, err
		}
		info, err := client.InfoByNumber(ctx, old.Number)
		if errors.Is(err, ethereum.NotFound) {
			return false, nil
		}
		return err == nil && info.Hash() != old.Hash, err
	})
	t.Require().NoErrorf(err, "%s did not replace old safe block %s", node, old)
}

func checkSafeWindow(t devtest.T, sys *presets.MantleMixedEL, start, end uint64) {
	nodes := []*dsl.L2ELNode{sys.L2EL, sys.L2ELB, sys.L2ELC}
	for _, node := range nodes {
		node.Reached(eth.Safe, end, 60)
	}
	for height := start; height <= end; height++ {
		ref, err := sys.L2EL.Escape().EthClient().InfoByNumber(t.Ctx(), height)
		t.Require().NoErrorf(err, "candidate reth block at height %d", height)
		for _, node := range nodes[1:] {
			got, err := node.Escape().EthClient().InfoByNumber(t.Ctx(), height)
			t.Require().NoErrorf(err, "%s block at height %d", node, height)
			t.Require().Equalf(ref.Root(), got.Root(), "height %d: %s stateRoot", height, node)
			t.Require().Equalf(ref.ReceiptHash(), got.ReceiptHash(), "height %d: %s receiptsRoot", height, node)
			t.Require().Equalf(ref.Hash(), got.Hash(), "height %d: %s blockHash", height, node)
		}
	}
	t.Logger().Info("All three execution clients agree on safe blocks", "first", start, "last", end)
}
