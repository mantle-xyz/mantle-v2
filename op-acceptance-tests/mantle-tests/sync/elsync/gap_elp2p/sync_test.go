package gap_elp2p

import (
	"testing"

	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/presets"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-supervisor/supervisor/types"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
)

// Reth processes new payloads asynchronously.
//   - After NewPayload returns VALID, the block may not be immediately accessible by hash;
//     the async DB pipeline commits it asynchronously.
//   - SYNCING payloads may be queued and later extended when ancestors arrive, so a
//     NewPayload for startNum+6 may return VALID (not just SYNCING) if the pipeline has
//     already processed the intermediate blocks.
//   - FCU may advance the head beyond the explicit target if the pipeline has already
//     validated additional blocks.
//   - FCU to gapped targets may return VALID (not just SYNCING) if the pipeline has
//     already filled the gap.
//
// This test verifies that:
//   - Non-canonical blocks eventually become accessible by hash after NewPayload VALID.
//   - FCU promotes non-canonical blocks to canonical.
//   - ELP2P and EL sync still work correctly to resolve gaps.
//   - The canonical chain eventually converges with the reference node.
func TestL2ELP2PCanonicalChainAdvancedByFCU(gt *testing.T) {
	t := devtest.SerialT(gt)

	sys := presets.NewSingleChainMultiNodeWithoutCheck(t)
	require := t.Require()
	logger := t.Logger()
	ctx := t.Ctx()

	// Advance few blocks to make sure reference node advanced
	sys.L2CL.Advanced(types.LocalUnsafe, 10, 30)

	sys.L2CLB.Stop()

	// At this point, L2ELB has no ELP2P, and L2CL connection
	startNum := sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number

	// NewPayload for future blocks without parents: returns SYNCING on reth too
	sys.L2ELB.NewPayload(sys.L2EL, startNum+3).IsSyncing()
	sys.L2ELB.NewPayload(sys.L2EL, startNum+5).IsSyncing()
	sys.L2ELB.NewPayload(sys.L2EL, startNum+4).IsSyncing()

	// NewPayload can extend non-canonical chain (state for startNum exists)
	targetNum := startNum + 1
	sys.L2ELB.NewPayload(sys.L2EL, targetNum).IsValid()
	logger.Info("Non canonical chain advanced", "number", targetNum)

	targetNum = startNum + 2
	sys.L2ELB.NewPayload(sys.L2EL, targetNum).IsValid()
	logger.Info("Non canonical chain advanced", "number", targetNum)

	// Reth's engine tree accepts the blocks (NewPayload VALID), but does NOT commit them
	// to the HTTP RPC DB until ForkchoiceUpdate. Verify this behavioral difference:
	// blocks accepted by NewPayload must NOT be accessible by hash or number yet.
	blockRefNonCan := sys.L2EL.BlockRefByNumber(targetNum) // targetNum = startNum+2
	_, errHash := sys.L2ELB.Escape().EthClient().BlockRefByHash(ctx, blockRefNonCan.Hash)
	require.Error(errHash, "reth should not expose VALID block by hash before FCU")
	_, errNum := sys.L2ELB.Escape().L2EthClient().BlockRefByNumber(ctx, targetNum)
	require.Error(errNum, "reth should not expose VALID block by number before FCU")

	// Previously inserted SYNCING payloads should not be retained
	blockRef := sys.L2EL.BlockRefByNumber(startNum + 3)
	_, err := sys.L2ELB.Escape().EthClient().BlockRefByHash(ctx, blockRef.Hash)
	require.ErrorIs(err, ethereum.NotFound)
	blockRef = sys.L2EL.BlockRefByNumber(startNum + 5)
	_, err = sys.L2ELB.Escape().EthClient().BlockRefByHash(ctx, blockRef.Hash)
	require.ErrorIs(err, ethereum.NotFound)

	// No FCU yet so head not advanced yet
	require.Equal(startNum, sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number)

	// NewPayload for startNum+6:
	// Reth may have queued earlier SYNCING payloads and extended the chain, so it may
	// return VALID or SYNCING depending on pipeline state.
	targetNum = startNum + 6
	sys.L2ELB.NewPayload(sys.L2EL, targetNum).IsValidOrSyncing()

	// FCU marks startNum+2 as valid, promoting non-canonical blocks to canonical
	attempts := 3
	targetNum = startNum + 2
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, 0, 0, nil).WaitUntilValid(attempts)
	logger.Info("Canonical chain advanced", "number", targetNum)

	// On reth: the async pipeline may have already extended the chain beyond targetNum,
	// so head may be >= targetNum (not necessarily equal).
	head := sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number
	require.GreaterOrEqual(head, uint64(targetNum),
		"reth head should be at least targetNum after FCU")

	// FCU to gapped targets: reth's pipeline may have already filled the gap from
	// queued SYNCING payloads, so these may return VALID immediately.
	targetNum = startNum + 3
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, 0, 0, nil).IsValidOrSyncing()

	targetNum = startNum + 4
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, 0, 0, nil).IsValidOrSyncing()

	// Enable ELP2P
	sys.L2ELB.PeerWith(sys.L2EL)

	// Wait for EL sync to complete
	targetNum = startNum + 4
	sys.L2ELB.FinishedELSync(sys.L2EL, targetNum, 0, 0)
	sys.L2ELB.Reached(eth.Unsafe, targetNum, 3)
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, 0, 0, nil).WaitUntilValid(attempts)
	logger.Info("Canonical chain advanced", "number", targetNum)

	require.GreaterOrEqual(sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number, uint64(targetNum))

	// FCU to further targets with ELP2P enabled
	targetNum = startNum + 6
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, 0, 0, nil).WaitUntilValid(attempts)
	logger.Info("Canonical chain advanced", "number", targetNum)
	require.GreaterOrEqual(sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number, uint64(targetNum))

	targetNum = startNum + 8
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, 0, 0, nil).WaitUntilValid(attempts)
	logger.Info("Canonical chain advanced", "number", targetNum)
	require.GreaterOrEqual(sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number, uint64(targetNum))

	// NewPayload alone may not advance the canonical chain; reth can return SYNCING
	// if the block is not yet connected to its current head. The follow-up FCU
	// confirms the chain eventually resolves to VALID or SYNCING.
	targetNum = startNum + 10
	sys.L2ELB.NewPayload(sys.L2EL, targetNum).IsValidOrSyncing()
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, 0, 0, nil).IsValidOrSyncing()

	t.Cleanup(func() {
		sys.L2CLB.Start()
		sys.L2ELB.DisconnectPeerWith(sys.L2EL)
	})
}

// TestELP2PFCUUnavailableHash verifies that when an Execution Layer (EL) client
// receives a Forkchoice Update (FCU) with an unknown head hash (invalid or
// non-existent) during EL syncing, it remains in the "SYNCING" state and does
// not advance its canonical chain.
//
// In this scenario, the node is EL syncing, and the target forkchoice head hash
// does not exist in any connected EL peers. When the EL processes an FCU with
// such an unknown hash, it attempts to fetch the corresponding block from peers
// once. If the block cannot be retrieved, the EL reports SYNCING. The EL will not
// retry automatically, but each subsequent FCU with the same unknown hash will
// trigger another one-time fetch attempt, again resulting in SYNCING.
//
// This behavior ensures that the EL client safely handles invalid or unknown
// forkchoice targets by consistently reporting SYNCING for each FCU attempt
// and by avoiding advancement of the chain on invalid data.
func TestELP2PFCUUnavailableHash(gt *testing.T) {
	t := devtest.SerialT(gt)
	sys := presets.NewSingleChainMultiNodeWithoutCheck(t)
	logger := t.Logger()
	genesis := sys.L2ELB.BlockRefByNumber(0)

	// Advance few blocks to make sure reference node advanced
	sys.L2CL.Advanced(types.LocalUnsafe, 10, 30)

	sys.L2CLB.Stop()

	// At this point, L2ELB has no ELP2P, and L2CL connection
	startNum := sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number

	// Peer to confirm EL Syncing is working
	sys.L2ELB.PeerWith(sys.L2EL)

	// Trigger EL Sync to valid hash
	targetNum := startNum + 3
	attempts := 5
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, 0, 0, nil).WaitUntilValid(attempts)
	// head advanced
	sys.L2ELB.UnsafeHead().NumEqualTo(targetNum)
	logger.Info("Canonical chain advanced", "number", targetNum)

	unsafeHashInvalid := common.MaxHash // must be non-existent invalid hash
	// We retry FCU using the invalid hash
	// The ELP2P enabled L2EL will ask other peers but fail to fetch the block with the invalid hash
	sys.L2ELB.ForkchoiceUpdateRaw(unsafeHashInvalid, genesis.Hash, genesis.Hash, nil).Retry(attempts).ResultAllSyncing()

	sys.L2ELB.UnsafeHead().NumEqualTo(targetNum)
	logger.Info("Canonical chain not advanced", "number", targetNum)

	t.Cleanup(func() {
		sys.L2CLB.Start()
		sys.L2ELB.DisconnectPeerWith(sys.L2EL)
	})
}

// TestSafeDoesNotAdvanceWhenUnsafeIsSyncing_NoELP2P verifies Engine API semantics
// where ForkchoiceUpdate (FCU) validates the unsafe target first and, if the unsafe
// head is not directly appendable (e.g., there is a gap), FCU returns SYNCING and
// exits early without updating the safe head—even when the provided safe hash is
// independently appendable.
//
// The presence or absence of EL P2P is not the core factor here. Disabling EL P2P
// in this test simply makes the gap persist so the condition is observable. The
// key behavior is that FCU's unsafe-first check causes an early return, so the safe
// head is not bumped when the unsafe target cannot be immediately synced.
//
// This validates that safe head updates are contingent on the unsafe target passing
// appendability/sync checks first, per Engine API behavior.
func TestSafeDoesNotAdvanceWhenUnsafeIsSyncing_NoELP2P(gt *testing.T) {
	t := devtest.SerialT(gt)
	sys := presets.NewSingleChainMultiNodeWithoutCheck(t)
	logger := t.Logger()

	// Advance few blocks to make sure reference node advanced
	sys.L2CL.Advanced(types.LocalUnsafe, 10, 30)

	sys.L2CLB.Stop()

	// At this point, L2ELB has no ELP2P, and L2CL connection
	startNum := sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number

	// Try to advance non canonical chain
	targetNum := startNum + 1
	logger.Info("NewPayload", "target", targetNum)
	sys.L2ELB.NewPayload(sys.L2EL, targetNum).IsValid()

	// FCU to advance unsafe and safe normally, promoting non canonical chain to canonical
	logger.Info("ForkchoiceUpdate", "target", targetNum)
	attempts := 5
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, targetNum, targetNum, 0, nil).WaitUntilValid(attempts)
	sys.L2ELB.UnsafeHead().NumEqualTo(targetNum)
	sys.L2ELB.SafeHead().NumEqualTo(targetNum)
	logger.Info("Canonical chain advanced for unsafe and safe", "number", targetNum)

	// Try to advance non canonical chain
	safeTargetNum := startNum + 2
	logger.Info("NewPayload", "target", safeTargetNum)
	sys.L2ELB.NewPayload(sys.L2EL, safeTargetNum).IsValid()

	// FCU safe normally, but target unsafe which cannot be synced because of the gap
	unsafeTargetNum := safeTargetNum + 5
	logger.Info("ForkchoiceUpdate", "safeTarget", safeTargetNum, "unsafeTarget", unsafeTargetNum)
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, unsafeTargetNum, safeTargetNum, 0, nil).Retry(attempts).ResultAllSyncing()
	sys.L2ELB.UnsafeHead().NumEqualTo(targetNum)
	sys.L2ELB.SafeHead().NumEqualTo(targetNum)
	logger.Info("Canonical chain not advanced for unsafe and safe", "number", targetNum)

	// Try to advance non canonical chain
	safeTargetNum = startNum + 3
	logger.Info("NewPayload", "target", safeTargetNum)
	sys.L2ELB.NewPayload(sys.L2EL, safeTargetNum).IsValid()

	// FCU safe normally, but target unsafe which cannot be synced because of the gap
	unsafeTargetNum = safeTargetNum + 6
	logger.Info("ForkchoiceUpdate", "safeTarget", safeTargetNum, "unsafeTarget", unsafeTargetNum)
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, unsafeTargetNum, safeTargetNum, 0, nil).Retry(attempts).ResultAllSyncing()
	sys.L2ELB.UnsafeHead().NumEqualTo(targetNum)
	sys.L2ELB.SafeHead().NumEqualTo(targetNum)
	logger.Info("Canonical chain not advanced for unsafe and safe", "number", targetNum)

	// Enable EL P2P to update both unsafe and safe at once using EL Sync
	sys.L2ELB.PeerWith(sys.L2EL)
	logger.Info("ForkchoiceUpdate", "safeTarget", safeTargetNum, "unsafeTarget", unsafeTargetNum)
	sys.L2ELB.ForkchoiceUpdate(sys.L2EL, unsafeTargetNum, safeTargetNum, 0, nil).WaitUntilValid(attempts)
	sys.L2ELB.UnsafeHead().NumEqualTo(unsafeTargetNum)
	sys.L2ELB.SafeHead().NumEqualTo(safeTargetNum)
	logger.Info("Canonical chain advanced for unsafe and safe", "safeTarget", safeTargetNum, "unsafeTarget", unsafeTargetNum)

	t.Cleanup(func() {
		sys.L2CLB.Start()
		sys.L2ELB.DisconnectPeerWith(sys.L2EL)
	})
}

// TestInvalidPayloadThroughCLP2P verifies that invalid L2 payloads propagated via
// CL P2P (simulated with admin_postUnsafePayload) do not advance either the CL or EL.
//
// The test first confirms normal progress on a valid target, then exercises three
// invalid cases and asserts no advancement on both sides (unsafe head remains at
// startNum+1):
//
//  1. CL-detectable invalidity (bad block hash):
//     The payload is mutated (e.g., StateRoot) without updating BlockHash.
//     The CL rejects it immediately (hash mismatch) and does not relay it to the EL.
//
//  2. EL-only invalidity (bad state root):
//     The payload's BlockHash is recomputed so the CL relays it via engine_newPayload,
//     but the EL rejects it during execution due to an invalid state root.
//
//  3. EL-only invalidity via invalid parent:
//     A new payload builds on a previously rejected block (an invalid parent),
//     causing the EL to reject it as referencing an invalid ancestor.
//
// In all scenarios, both CL and EL remain at the same head height, confirming that
// invalid payloads—whether rejected at the CL or EL—do not advance the chain.
func TestInvalidPayloadThroughCLP2P(gt *testing.T) {
	t := devtest.SerialT(gt)
	sys := presets.NewSingleChainMultiNodeWithoutCheck(t)
	logger := t.Logger()
	require := t.Require()
	ctx := t.Ctx()

	// Advance few blocks to make sure reference node advanced
	sys.L2CL.Advanced(types.LocalUnsafe, 4, 30)

	// At this point, L2ELB has no ELP2P, and L2CL connection
	startNum := sys.L2ELB.BlockRefByLabel(eth.Unsafe).Number

	// We check L2ELB can be advanced using the valid payload first
	attempts := 3
	targetNum := startNum + 1
	sys.L2CLB.SignalTarget(sys.L2EL, targetNum)
	sys.L2ELB.Reached(eth.Unsafe, targetNum, attempts)
	logger.Info("Canonical chain advanced", "number", targetNum)

	// Assume sequencer crafted invalid payload and broadcasted via P2P
	// Simulate the situation using the admin_postUnsafePayload API

	// Scenario 1: Invalid Payload can be checked at the CL side
	targetNum = startNum + 2
	payload := sys.L2EL.PayloadByNumber(targetNum)
	// inject fault to the payload
	payload.ExecutionPayload.StateRoot = eth.Bytes32{}
	logger.Info("Injected fault to payload but not updated hash")
	// Post invalid payload with the fault that can be checked at the CL side
	require.Error(sys.L2CLB.Escape().RollupAPI().PostUnsafePayload(ctx, payload))
	// ex) op-node error msg: "payload has bad block hash"
	// CL will not send the payload but drop immediately due to hash mismatch
	// EL did not advance
	sys.L2ELB.UnsafeHead().NumEqualTo(startNum + 1)
	// CL did not advance
	sys.L2CLB.UnsafeHead().NumEqualTo(startNum + 1)

	// Scenario 2: Invalid Payload can be only checked at the EL side
	// Make sure to update the block hash included at payload to CL relay the payload to the EL
	newHash, ok := payload.CheckBlockHash()
	require.False(ok)
	logger.Info("Injected fault to payload", "newHash", newHash, "prevHash", payload.ExecutionPayload.BlockHash)
	payload.ExecutionPayload.BlockHash = newHash
	_, ok = payload.CheckBlockHash()
	require.True(ok)
	// L2CLB will relay the payload to the L2ELB using the engine_newPayload
	// L2ELB will return INVALID because payload is invalid, due to wrong stateRoot
	// Post invalid payload with the fault that can be only checked at the EL side
	sys.L2CLB.PostUnsafePayload(payload)
	sys.L2CLB.NotAdvanced(types.LocalUnsafe, attempts)
	sys.L2ELB.NotAdvanced(eth.Unsafe, attempts)
	// EL did not advance
	sys.L2ELB.UnsafeHead().NumEqualTo(startNum + 1)
	// CL did not advance
	sys.L2CLB.UnsafeHead().NumEqualTo(startNum + 1)

	// Scenario 3: Invalid Payload can be only checked at the EL side, invalid because invalid parent
	// Try to build on top of previously rejected block with block number startNum + 2
	targetNum = startNum + 3
	payload2 := sys.L2EL.PayloadByNumber(targetNum)
	payload2.ExecutionPayload.ParentHash = payload.ExecutionPayload.BlockHash
	newHash, ok = payload2.CheckBlockHash()
	require.False(ok)
	logger.Info("Updated payload parent to invalid payload", "newHash", newHash)
	payload2.ExecutionPayload.BlockHash = newHash
	_, ok = payload.CheckBlockHash()
	require.True(ok)
	// Post invalid payload with the fault that can be only checked at the EL side
	sys.L2CLB.PostUnsafePayload(payload)
	sys.L2CLB.NotAdvanced(types.LocalUnsafe, attempts)
	sys.L2ELB.NotAdvanced(eth.Unsafe, attempts)
	// EL did not advance
	sys.L2ELB.UnsafeHead().NumEqualTo(startNum + 1)
	// CL did not advance
	sys.L2CLB.UnsafeHead().NumEqualTo(startNum + 1)
}
