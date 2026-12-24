package test

import (
	"context"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/sources"
)

const gasLimit = eth.Uint64Quantity(30_000_000)

// Start each Engine API case on a fresh chain.
func runEngineAPITests(t *testing.T, sd *e2eutils.SetupData, newClient func(t *testing.T) *sources.EngineClient) {
	newTestHelper := func(t *testing.T) *testHelper {
		return newEngineHelper(t, sd, newClient(t))
	}

	t.Run("CreateBlock", func(t *testing.T) {
		api := newTestHelper(t)

		block := api.addBlock()
		api.assert.Equal(block.BlockHash, api.headHash(), "should create and import new block")
	})

	t.Run("IncludeRequiredTransactions", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)

		to := common.Address{2}
		tx, err := (&optypes.DepositTx{
			From: common.Address{1}, To: &to, Mint: big.NewInt(1), Value: big.NewInt(1), Gas: 50_000,
		}).MarshalBinary()
		api.assert.NoError(err)
		block := api.addBlock(tx)
		api.assert.Equal(block.BlockHash, api.headHash(), "should create and import new block")
		imported, err := api.engine.PayloadByHash(api.ctx, block.BlockHash)
		api.assert.NoError(err)
		api.assert.Len(imported.ExecutionPayload.Transactions, 2, "L1 info and required deposit")
		api.assert.Equal(eth.Data(tx), imported.ExecutionPayload.Transactions[1])
		api.assert.NotEqual(eth.Bytes32(genesis.Root), block.StateRoot)
		balance, err := api.engine.BalanceAt(api.ctx, to, new(big.Int).SetUint64(uint64(block.BlockNumber)))
		api.assert.NoError(err, "imported block state should be available")
		api.assert.Equal(big.NewInt(1), balance, "recipient should receive the deposit")
	})

	t.Run("IgnoreUpdateHeadToOlderBlock", func(t *testing.T) {
		api := newTestHelper(t)
		genesisHash := api.headHash()
		api.addBlock()
		block := api.addBlock()
		api.assert.Equal(block.BlockHash, api.headHash(), "should have extended chain")

		api.forkChoiceUpdated(genesisHash, genesisHash, genesisHash)
		api.assert.Equal(block.BlockHash, api.headHash(), "should not have reset chain head")
	})

	t.Run("AllowBuildingOnOlderBlock", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)
		api.addBlock()
		block := api.addBlock()
		api.assert.Equal(block.BlockHash, api.headHash(), "should have extended chain")

		envelope := api.buildPayload(genesis, eth.Uint64Quantity(genesis.Time+3))
		api.assert.Equal(block.BlockHash, api.headHash(), "should not reset chain head while building on the old parent")

		payload := envelope.ExecutionPayload
		api.assert.Equal(genesis.Hash(), payload.ParentHash, "should have old block as parent")

		api.newPayload(envelope)
		api.forkChoiceUpdated(payload.BlockHash, genesis.Hash(), genesis.Hash())
		api.assert.Equal(payload.BlockHash, api.headHash(), "should reorg to block built on old parent")
	})

	t.Run("RejectInvalidAttributes", func(t *testing.T) {
		api := newTestHelper(t)
		head := api.header(eth.Unsafe)
		ts := eth.Uint64Quantity(head.Time + sd.RollupCfg.BlockTime)
		check := func(attrs *eth.PayloadAttributes, reason string) {
			t.Helper()
			result, err := api.engine.ForkchoiceUpdate(api.ctx, &eth.ForkchoiceState{HeadBlockHash: head.Hash()}, attrs)
			api.assertFCUError(result, err, eth.InvalidParams)
			api.assert.ErrorContains(err, reason)
		}
		attrs := PayloadAttributes(t, sd, head, ts)
		attrs.GasLimit = nil
		check(attrs, "MissingGasLimitInPayloadAttributes")

		attrs = PayloadAttributes(t, sd, head, ts)
		if sd.RollupCfg.IsMantleArsia(uint64(ts)) {
			attrs.MinBaseFee = nil
			check(attrs, "MissingMinBaseFeeInPayloadAttributes")
		} else {
			attrs.MinBaseFee = new(uint64)
			check(attrs, "MinBaseFeeNotAllowedBeforeJovian")
		}
	})

	t.Run("NewPayloadV4", func(t *testing.T) {
		api := newTestHelper(t)
		parent := api.header(eth.Unsafe)
		ts := eth.Uint64Quantity(parent.Time + sd.RollupCfg.BlockTime)
		api.assert.Equal(eth.NewPayloadV4, sd.RollupCfg.NewPayloadVersion(uint64(ts)))
		envelope := api.buildPayload(parent, ts)
		payload := envelope.ExecutionPayload
		api.assert.NotNil(payload.WithdrawalsRoot)

		// Reject an incomplete payload before attempting block execution.
		invalid := *payload
		invalid.WithdrawalsRoot = nil
		result, err := api.engine.NewPayload(api.ctx, &invalid, envelope.ParentBeaconBlockRoot)
		api.assert.Nil(result)
		var rpcErr rpc.Error
		api.assert.ErrorAs(err, &rpcErr)
		api.assert.Equal(eth.InvalidParams, eth.ErrorCode(rpcErr.ErrorCode()))
		api.assert.ErrorContains(err, "withdrawalsRoot")

		// Resubmission is idempotent and only FCU can change the canonical head.
		for range 2 {
			r, err := api.callNewPayload(envelope)
			api.assert.NoError(err)
			api.assert.Equal(eth.ExecutionValid, r.Status)
			api.assert.Equal(&payload.BlockHash, r.LatestValidHash)
			api.assert.Equal(parent.Hash(), api.headHash())
		}
		api.forkChoiceUpdated(payload.BlockHash, parent.Hash(), parent.Hash())
		api.assert.Equal(payload.BlockHash, api.headHash())
	})

	t.Run("RejectBlockWithInvalidStateTransition", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)

		// Build a valid block
		envelope := api.buildPayload(genesis, eth.Uint64Quantity(genesis.Time+2))

		// But then make it invalid by changing the state root
		envelope.ExecutionPayload.StateRoot = eth.Bytes32(genesis.TxHash)
		updateBlockHash(envelope)

		r, err := api.callNewPayload(envelope)
		api.assert.NoError(err)
		api.assert.Equal(eth.ExecutionInvalid, r.Status)
	})

	t.Run("RejectBlockWithSameTimeAsParent", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)

		// Start with a valid time
		envelope := api.buildPayload(genesis, eth.Uint64Quantity(genesis.Time+1))

		// Then make it invalid to check NewPayload rejects it
		envelope.ExecutionPayload.Timestamp = eth.Uint64Quantity(genesis.Time)
		updateBlockHash(envelope)

		r, err := api.callNewPayload(envelope)
		api.assert.NoError(err)
		api.assert.Equal(eth.ExecutionInvalid, r.Status)
	})

	t.Run("RejectBlockWithTimeBeforeParent", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)

		// Start with a valid time
		envelope := api.buildPayload(genesis, eth.Uint64Quantity(genesis.Time+1))

		// Then make it invalid to check NewPayload rejects it
		envelope.ExecutionPayload.Timestamp = eth.Uint64Quantity(genesis.Time - 1)
		updateBlockHash(envelope)

		r, err := api.callNewPayload(envelope)
		api.assert.NoError(err)
		api.assert.Equal(eth.ExecutionInvalid, r.Status)
	})

	t.Run("RejectCreateBlockWithSameTimeAsParent", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)
		result, err := api.tryBuild(genesis, eth.Uint64Quantity(genesis.Time), gasLimit)
		api.assertFCUError(result, err, eth.InvalidPayloadAttributes)
	})

	t.Run("RejectCreateBlockWithTimeBeforeParent", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)
		result, err := api.tryBuild(genesis, eth.Uint64Quantity(genesis.Time-1), gasLimit)
		api.assertFCUError(result, err, eth.InvalidPayloadAttributes)
	})

	t.Run("UpdateSafeAndFinalizedHead", func(t *testing.T) {
		api := newTestHelper(t)

		finalized := api.addBlock()
		safe := api.addBlock()
		head := api.addBlock()

		api.forkChoiceUpdated(head.BlockHash, safe.BlockHash, finalized.BlockHash)
		api.assert.Equal(head.BlockHash, api.headHash(), "should update head block")
		api.assert.Equal(safe.BlockHash, api.header(eth.Safe).Hash(), "should update safe block")
		api.assert.Equal(finalized.BlockHash, api.header(eth.Finalized).Hash(), "should update finalized block")
	})

	t.Run("RejectSafeHeadWhenNotAncestor", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)

		api.addBlock()
		chainA2 := api.addBlock()
		chainA3 := api.addBlock()

		chainB1 := api.addBlockWithParent(genesis, eth.Uint64Quantity(genesis.Time+3))

		result, err := api.engine.ForkchoiceUpdate(api.ctx, &eth.ForkchoiceState{
			HeadBlockHash:      chainA3.BlockHash,
			SafeBlockHash:      chainB1.BlockHash,
			FinalizedBlockHash: chainA2.BlockHash,
		}, nil)
		api.assertFCUError(result, err, eth.InvalidForkchoiceState)
	})

	t.Run("RejectFinalizedHeadWhenNotAncestor", func(t *testing.T) {
		api := newTestHelper(t)
		genesis := api.header(eth.Unsafe)

		api.addBlock()
		chainA2 := api.addBlock()
		chainA3 := api.addBlock()

		chainB1 := api.addBlockWithParent(genesis, eth.Uint64Quantity(genesis.Time+3))

		result, err := api.engine.ForkchoiceUpdate(api.ctx, &eth.ForkchoiceState{
			HeadBlockHash:      chainA3.BlockHash,
			SafeBlockHash:      chainA2.BlockHash,
			FinalizedBlockHash: chainB1.BlockHash,
		}, nil)
		api.assertFCUError(result, err, eth.InvalidForkchoiceState)
	})
}

// Updates the block hash to the expected value based on the other fields in the payload
func updateBlockHash(envelope *eth.ExecutionPayloadEnvelope) {
	// And fix up the block hash
	newHash, _ := envelope.CheckBlockHash()
	envelope.ExecutionPayload.BlockHash = newHash
}

type testHelper struct {
	t      *testing.T
	ctx    context.Context
	engine *sources.EngineClient
	sd     *e2eutils.SetupData
	assert *require.Assertions
}

func newEngineHelper(t *testing.T, sd *e2eutils.SetupData, engine *sources.EngineClient) *testHelper {
	t.Helper()
	h := &testHelper{t: t, ctx: t.Context(), engine: engine, sd: sd, assert: require.New(t)}
	h.assert.Equal(sd.RollupCfg.Genesis.L2.Hash, h.headHash(), "execution and rollup genesis must match")
	return h
}

// An RPC error has no result. Check the Engine error code so a connection
// failure or malformed request cannot satisfy a negative case.
func (h *testHelper) assertFCUError(result *eth.ForkchoiceUpdatedResult, err error, code eth.ErrorCode) {
	h.t.Helper()
	var rpcErr rpc.Error
	h.assert.ErrorAs(err, &rpcErr)
	h.assert.Equal(code, eth.ErrorCode(rpcErr.ErrorCode()))
	h.assert.Nil(result)
}

func (h *testHelper) header(label eth.BlockLabel) *types.Header {
	h.t.Helper()
	info, err := h.engine.InfoByLabel(h.ctx, label)
	h.assert.NoError(err)
	return info.Header()
}

func (h *testHelper) headHash() common.Hash {
	return h.header(eth.Unsafe).Hash()
}

func (h *testHelper) addBlock(txs ...eth.Data) *eth.ExecutionPayload {
	head := h.header(eth.Unsafe)
	return h.addBlockWithParent(head, eth.Uint64Quantity(head.Time+h.sd.RollupCfg.BlockTime), txs...)
}

func (h *testHelper) addBlockWithParent(head *types.Header, timestamp eth.Uint64Quantity, txs ...eth.Data) *eth.ExecutionPayload {
	prevHead := h.headHash()
	envelope := h.buildPayload(head, timestamp, txs...)
	block := envelope.ExecutionPayload

	h.assert.Equal(timestamp, block.Timestamp, "should create block with correct timestamp")
	h.assert.Equal(head.Hash(), block.ParentHash, "should have correct parent")
	h.assert.Len(block.Transactions, 1+len(txs))

	h.newPayload(envelope)

	// Should not have changed the chain head yet
	h.assert.Equal(prevHead, h.headHash())

	h.forkChoiceUpdated(block.BlockHash, head.Hash(), head.Hash())
	h.assert.Equal(block.BlockHash, h.headHash())
	return block
}

func (h *testHelper) forkChoiceUpdated(head common.Hash, safe common.Hash, finalized common.Hash) {
	h.t.Log("forkChoiceUpdated", "head", head, "safe", safe, "finalized", finalized)
	result, err := h.engine.ForkchoiceUpdate(h.ctx, &eth.ForkchoiceState{
		HeadBlockHash:      head,
		SafeBlockHash:      safe,
		FinalizedBlockHash: finalized,
	}, nil)
	h.assert.NoError(err)
	h.assert.Equal(eth.ExecutionValid, result.PayloadStatus.Status, "forkChoiceUpdated should return valid")
	h.assert.Nil(result.PayloadStatus.ValidationError, "should not have validation error when valid")
	h.assert.Nil(result.PayloadID, "should not provide payload ID when block building not requested")
}

func (h *testHelper) buildPayload(head *types.Header, newBlockTimestamp eth.Uint64Quantity, txs ...eth.Data) *eth.ExecutionPayloadEnvelope {
	result, err := h.tryBuild(head, newBlockTimestamp, gasLimit, txs...)
	h.assert.NoError(err)
	h.assert.Equal(eth.ExecutionValid, result.PayloadStatus.Status)
	h.assert.NotNil(result.PayloadID)
	envelope, err := h.engine.GetPayload(h.ctx, eth.PayloadInfo{ID: *result.PayloadID, Timestamp: uint64(newBlockTimestamp)})
	h.assert.NoError(err)
	h.assert.NotNil(envelope)
	h.assert.NotNil(envelope.ExecutionPayload)
	return envelope
}

// Use the same fork fields for valid and invalid builds so the latter reach the intended validation.
func (h *testHelper) tryBuild(head *types.Header, newBlockTimestamp, limit eth.Uint64Quantity, txs ...eth.Data) (*eth.ForkchoiceUpdatedResult, error) {
	h.t.Log("Start block building", "head", head.Hash(), "timestamp", newBlockTimestamp)
	attr := PayloadAttributes(h.t, h.sd, head, newBlockTimestamp)
	attr.Transactions = append(attr.Transactions, txs...)
	attr.GasLimit = &limit
	fcState := &eth.ForkchoiceState{
		HeadBlockHash:      head.Hash(),
		SafeBlockHash:      head.Hash(),
		FinalizedBlockHash: head.Hash(),
	}
	return h.engine.ForkchoiceUpdate(h.ctx, fcState, attr)
}

// PayloadAttributes builds on the same L1 origin throughout a test chain.
// Even blocks without user transactions need the L1-info deposit for Arsia DA accounting.
func PayloadAttributes(t require.TestingT, sd *e2eutils.SetupData, parent *types.Header, timestamp eth.Uint64Quantity) *eth.PayloadAttributes {
	cfg := sd.RollupCfg
	sys := cfg.Genesis.SystemConfig
	ts := uint64(timestamp)
	origin := eth.BlockToInfo(sd.L1Cfg.ToBlock())
	info, err := derive.L1InfoDepositBytes(cfg, sd.L1Cfg.Config, sys, parent.Number.Uint64()+1, origin, ts)
	require.NoError(t, err)
	attr := &eth.PayloadAttributes{
		Timestamp:    timestamp,
		PrevRandao:   eth.Bytes32(parent.MixDigest),
		Transactions: []eth.Data{info},
		NoTxPool:     true,
		GasLimit:     (*eth.Uint64Quantity)(&sys.GasLimit),
	}
	if cfg.IsCanyon(ts) || cfg.IsMantleSkadi(ts) {
		attr.Withdrawals = &types.Withdrawals{}
	}
	if cfg.IsEcotone(ts) || cfg.IsMantleSkadi(ts) {
		attr.ParentBeaconBlockRoot = &common.Hash{}
	}
	if cfg.IsHolocene(ts) {
		attr.EIP1559Params = &sys.EIP1559Params
	}
	if cfg.IsJovian(ts) {
		attr.MinBaseFee = &sys.MinBaseFee
	}
	return attr
}

func (h *testHelper) callNewPayload(envelope *eth.ExecutionPayloadEnvelope) (*eth.PayloadStatusV1, error) {
	return h.engine.NewPayload(h.ctx, envelope.ExecutionPayload, envelope.ParentBeaconBlockRoot)
}

func (h *testHelper) newPayload(envelope *eth.ExecutionPayloadEnvelope) {
	h.t.Log("newPayload", "hash", envelope.ExecutionPayload.BlockHash)
	r, err := h.callNewPayload(envelope)
	h.assert.NoError(err)
	h.assert.Equal(eth.ExecutionValid, r.Status)
	h.assert.Nil(r.ValidationError)
}
