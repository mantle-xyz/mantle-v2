package helpers

import (
	altda "github.com/ethereum-optimism/optimism/op-alt-da"
	batcherFlags "github.com/ethereum-optimism/optimism/op-batcher/flags"
	upgradesHelpers "github.com/ethereum-optimism/optimism/op-e2e/actions/mantleupgrades/helpers"
	"github.com/ethereum-optimism/optimism/op-e2e/actions/upgrades/helpers"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-node/rollup/sync"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"
)

func SetupSequencerTest(t Testing, sd *e2eutils.SetupData, log log.Logger, opts ...SequencerOpt) (*L1Miner, *L2Engine, *L2Sequencer) {
	jwtPath := e2eutils.WriteDefaultJWT(t)
	cfg := DefaultSequencerConfig()
	for _, opt := range opts {
		opt(cfg)
	}

	miner := NewL1Miner(t, log.New("role", "l1-miner"), sd.L1Cfg)

	l1F, err := sources.NewL1Client(miner.RPCClient(), log, nil, sources.L1ClientDefaultConfig(sd.RollupCfg, false, sources.RPCKindStandard))
	require.NoError(t, err)
	engine := NewL2Engine(t, log.New("role", "sequencer-engine"), sd.L2Cfg, jwtPath)
	l2Cl := engine.ActionClient(t, sd.RollupCfg)
	sequencer := NewL2Sequencer(t, log.New("role", "sequencer"), l1F, miner.BlobStore(), altda.Disabled, l2Cl, sd.RollupCfg, sd.L1Cfg.Config, sd.DependencySet, 0)
	return miner, engine, sequencer
}

func SetupVerifier(t Testing, sd *e2eutils.SetupData, log log.Logger,
	l1F derive.L1Fetcher, blobSrc derive.L1BlobsFetcher, syncCfg *sync.Config, opts ...VerifierOpt) (*L2Engine, *L2Verifier) {
	cfg := DefaultVerifierCfg()
	for _, opt := range opts {
		opt(cfg)
	}
	jwtPath := e2eutils.WriteDefaultJWT(t)
	engine := NewL2Engine(t, log.New("role", "verifier-engine"), sd.L2Cfg, jwtPath)
	engCl := engine.ActionClient(t, sd.RollupCfg)
	verifier := NewL2Verifier(t, log.New("role", "verifier"), l1F, blobSrc, altda.Disabled, engCl, sd.RollupCfg, sd.L1Cfg.Config, sd.DependencySet, syncCfg, cfg.SafeHeadListener)
	return engine, verifier
}

func SetupVerifierOnlyTest(t Testing, sd *e2eutils.SetupData, log log.Logger) (*L1Miner, *L2Engine, *L2Verifier) {
	miner := NewL1Miner(t, log, sd.L1Cfg)
	l1Cl := miner.L1Client(t, sd.RollupCfg)
	engine, verifier := SetupVerifier(t, sd, log, l1Cl, miner.BlobStore(), &sync.Config{})
	return miner, engine, verifier
}

func SetupReorgTest(t Testing, config *e2eutils.TestParams, deltaTimeOffset *hexutil.Uint64) (*e2eutils.SetupData, *e2eutils.DeployParams, *L1Miner, *L2Sequencer, *L2Engine, *L2Verifier, *L2Engine, *L2Batcher) {
	dp := e2eutils.MakeDeployParams(t, config)
	helpers.ApplyDeltaTimeOffset(dp, deltaTimeOffset)

	sd := e2eutils.Setup(t, dp, DefaultAlloc)
	log := testlog.Logger(t, log.LevelDebug)

	return SetupReorgTestActors(t, dp, sd, log)
}

func SetupMantleReorgTest(t Testing, config *e2eutils.TestParams, arsiaTimeOffset *hexutil.Uint64, isSpanBatch bool) (*e2eutils.SetupData, *e2eutils.DeployParams, *L1Miner, *L2Sequencer, *L2Engine, *L2Verifier, *L2Engine, *L2Batcher) {
	dp := e2eutils.MakeMantleDeployParams(t, config)
	upgradesHelpers.ApplyArsiaTimeOffset(dp, arsiaTimeOffset)

	sd := e2eutils.SetupMantleNormal(t, dp, DefaultAlloc)
	log := testlog.Logger(t, log.LevelDebug)

	return SetupMantleReorgTestActors(t, dp, sd, log, isSpanBatch)
}

func SetupMantleReorgTestActors(t Testing, dp *e2eutils.DeployParams, sd *e2eutils.SetupData, log log.Logger, isSpanBatch bool) (*e2eutils.SetupData, *e2eutils.DeployParams, *L1Miner, *L2Sequencer, *L2Engine, *L2Verifier, *L2Engine, *L2Batcher) {
	miner, seqEngine, sequencer := SetupSequencerTest(t, sd, log)
	miner.ActL1SetFeeRecipient(common.Address{'A'})
	sequencer.ActL2PipelineFull(t)
	verifEngine, verifier := SetupVerifier(t, sd, log, miner.L1Client(t, sd.RollupCfg), miner.BlobStore(), &sync.Config{})
	rollupSeqCl := sequencer.RollupClient()
	batcher := NewL2Batcher(log, sd.RollupCfg, &BatcherCfg{
		MinL1TxSize:          0,
		MaxL1TxSize:          128_000,
		BatcherKey:           dp.Secrets.Batcher,
		ForceSubmitSpanBatch: true,
		DataAvailabilityType: batcherFlags.CalldataType,
	}, rollupSeqCl, miner.EthClient(), seqEngine.EngineClient(t, sd.RollupCfg))

	if !isSpanBatch {
		batcher = NewL2Batcher(log, sd.RollupCfg, &BatcherCfg{
			MinL1TxSize:              0,
			MaxL1TxSize:              128_000,
			BatcherKey:               dp.Secrets.Batcher,
			ForceSubmitSingularBatch: true,
			DataAvailabilityType:     batcherFlags.CalldataType,
		}, rollupSeqCl, miner.EthClient(), seqEngine.EngineClient(t, sd.RollupCfg))

	}
	return sd, dp, miner, sequencer, seqEngine, verifier, verifEngine, batcher
}

func SetupReorgTestActors(t Testing, dp *e2eutils.DeployParams, sd *e2eutils.SetupData, log log.Logger) (*e2eutils.SetupData, *e2eutils.DeployParams, *L1Miner, *L2Sequencer, *L2Engine, *L2Verifier, *L2Engine, *L2Batcher) {
	miner, seqEngine, sequencer := SetupSequencerTest(t, sd, log)
	miner.ActL1SetFeeRecipient(common.Address{'A'})
	sequencer.ActL2PipelineFull(t)
	verifEngine, verifier := SetupVerifier(t, sd, log, miner.L1Client(t, sd.RollupCfg), miner.BlobStore(), &sync.Config{})
	rollupSeqCl := sequencer.RollupClient()
	batcher := NewL2Batcher(log, sd.RollupCfg, DefaultBatcherCfg(dp),
		rollupSeqCl, miner.EthClient(), seqEngine.EngineClient(t, sd.RollupCfg))
	return sd, dp, miner, sequencer, seqEngine, verifier, verifEngine, batcher
}

// restartRPC lets a running rollup client reconnect to a fresh engine.
type restartRPC struct{ client.RPC }

// CheckRestartEngineFreshState checks L1 recovery and unsafe block rebuilding
// after losing all execution data without restarting the sequencer.
func CheckRestartEngineFreshState(t Testing, sd *e2eutils.SetupData, batcherCfg *BatcherCfg) {
	t.Helper()
	log := testlog.Logger(t, log.LevelDebug)
	jwtPath := e2eutils.WriteDefaultJWT(t)
	miner := NewL1Miner(t, log, sd.L1Cfg)
	l1F := miner.L1Client(t, sd.RollupCfg)
	defer l1F.Close()
	seqEng := NewL2Engine(t, log, sd.L2Cfg, jwtPath)
	engRPC := &restartRPC{seqEng.RPCClient()}
	l2Client, err := sources.NewEngineClient(engRPC, log, nil, sources.EngineClientDefaultConfig(sd.RollupCfg))
	require.NoError(t, err)
	sequencer := NewL2Sequencer(t, log, l1F, miner.BlobStore(), altda.Disabled, l2Client, sd.RollupCfg, sd.L1Cfg.Config, sd.DependencySet, 0)

	rollupClient := sequencer.RollupClient()
	defer rollupClient.Close()
	batcher := NewL2Batcher(log, sd.RollupCfg, batcherCfg, rollupClient, miner.EthClient(), l2Client)

	sequencer.ActL2PipelineFull(t)
	miner.ActEmptyBlock(t)

	buildAndSubmit := func() {
		sequencer.ActL1HeadSignal(t)
		sequencer.ActBuildToL1Head(t)
		batcher.ActSubmitAll(t)
		miner.ActL1StartBlock(12)(t)
		miner.ActL1IncludeTx(sd.RollupCfg.Genesis.SystemConfig.BatcherAddr)(t)
		miner.ActL1EndBlock(t)
		sequencer.ActL2PipelineFull(t)
	}
	buildAndSubmit()

	// finalize the L1 data (first block, and the new block with batch)
	miner.ActL1SafeNext(t)
	miner.ActL1SafeNext(t)
	miner.ActL1FinalizeNext(t)
	miner.ActL1FinalizeNext(t)
	sequencer.ActL1FinalizedSignal(t)
	sequencer.ActL1SafeSignal(t)

	// Only mark the second batch safe.
	buildAndSubmit()
	miner.ActL1SafeNext(t)
	sequencer.ActL1SafeSignal(t)

	// Leave the remaining blocks unbatched.
	miner.ActEmptyBlock(t)
	sequencer.ActL1HeadSignal(t)
	sequencer.ActBuildToL1Head(t)

	statusBeforeRestart := sequencer.SyncStatus()
	require.NotZero(t, statusBeforeRestart.FinalizedL2.L1Origin.Number)
	require.Less(t, statusBeforeRestart.FinalizedL2.L1Origin.Number, statusBeforeRestart.SafeL2.L1Origin.Number)
	require.Less(t, statusBeforeRestart.SafeL2.L1Origin.Number, statusBeforeRestart.UnsafeL2.L1Origin.Number)

	// Swap only the engine. Keep the original rollup client and sequencer.
	engRPC.Close()
	require.NoError(t, seqEng.Close())
	seqEngNew := NewL2Engine(t, log, sd.L2Cfg, jwtPath)
	engRPC.RPC = seqEngNew.RPCClient()
	defer engRPC.Close()

	engineHead := func(label eth.BlockLabel) eth.L2BlockRef {
		ref, err := l2Client.L2BlockRefByLabel(t.Ctx(), label)
		require.NoError(t, err, "engine %s head", label)
		return ref
	}

	require.Equal(t, sd.RollupCfg.Genesis.L2, engineHead(eth.Unsafe).ID())

	// The new engine cannot apply the rollup node's stale forkchoice.
	fc, err := l2Client.ForkchoiceUpdate(t.Ctx(), &eth.ForkchoiceState{
		HeadBlockHash:      statusBeforeRestart.UnsafeL2.Hash,
		SafeBlockHash:      statusBeforeRestart.SafeL2.Hash,
		FinalizedBlockHash: statusBeforeRestart.FinalizedL2.Hash,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, eth.ExecutionSyncing, fc.PayloadStatus.Status)

	// Mantle does not automatically reset derivation on a SYNCING response.
	// Request a reset through the node's admin API, then finalize the second batch.
	admin := sequencer.RPCClient()
	defer admin.Close()
	require.NoError(t, admin.CallContext(t.Ctx(), nil, "admin_resetDerivationPipeline"))
	miner.ActL1FinalizeNext(t)
	sequencer.ActL1FinalizedSignal(t)
	sequencer.ActL2PipelineFull(t)

	// L1 now finalizes both batches. The unbatched suffix must be absent.
	for _, label := range []eth.BlockLabel{eth.Safe, eth.Finalized, eth.Unsafe} {
		require.Equal(t, statusBeforeRestart.SafeL2, engineHead(label), "recovered %s head", label)
	}
	require.Equal(t, statusBeforeRestart.SafeL2, sequencer.L2Unsafe())
	require.Equal(t, statusBeforeRestart.SafeL2, sequencer.L2Safe())
	require.Equal(t, statusBeforeRestart.SafeL2, sequencer.L2Finalized())

	// The unbatched blocks contain only deposits and can be rebuilt exactly.
	sequencer.ActL1HeadSignal(t)
	sequencer.ActBuildToL1Head(t)
	require.Equal(t, statusBeforeRestart.UnsafeL2, engineHead(eth.Unsafe))
	require.Equal(t, statusBeforeRestart.UnsafeL2, sequencer.L2Unsafe())
}
