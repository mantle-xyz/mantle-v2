package proofs

import (
	"os"
	"testing"

	altda "github.com/ethereum-optimism/optimism/op-alt-da"
	actionsHelpers "github.com/ethereum-optimism/optimism/op-e2e/actions/helpers"
	"github.com/ethereum-optimism/optimism/op-e2e/actions/mantletests/proofs/helpers"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils"
	"github.com/ethereum-optimism/optimism/op-node/node/safedb"
	"github.com/ethereum-optimism/optimism/op-node/rollup/sync"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"
)

const (
	BadSignature int64 = iota
	NotEnoughBalance
)

func submitBadBatch(t actionsHelpers.Testing, env *helpers.L2ProofEnv, fault int64) {
	t.Helper()
	// A valid sibling distinguishes dropping all user transactions from
	// silently skipping just the invalid transaction.
	env.Bob.L2.ActResetTxOpts(t)
	env.Bob.L2.ActSetTxToAddr(&env.Dp.Addresses.Alice)(t)
	env.Bob.L2.ActMakeTx(t)
	env.Alice.L2.ActResetTxOpts(t)
	env.Alice.L2.ActSetTxToAddr(&env.Dp.Addresses.Bob)(t)
	env.Alice.L2.ActMakeTx(t)

	env.Sequencer.ActL2StartBlock(t)
	env.Engine.ActL2IncludeTx(env.Bob.Address())(t)
	env.Engine.ActL2IncludeTx(env.Alice.Address())(t)
	env.Sequencer.ActL2EndBlock(t)
	env.Bob.L2.ActCheckReceiptStatusOfLastTx(true)(t)
	env.Alice.L2.ActCheckReceiptStatusOfLastTx(true)(t)

	submitInvalidLastTx(t, env, fault, 2)
}

func submitInvalidLastTx(t actionsHelpers.Testing, env *helpers.L2ProofEnv, fault int64, users int) {
	t.Helper()
	// Instruct the batcher to corrupt the last user transaction in the block.
	env.Batcher.ActL2BatchBuffer(t, actionsHelpers.WithBlockModifier(func(block *eth.ExecutionPayload) *eth.ExecutionPayload {
		indexes := actionsHelpers.PayloadUserTxIndexes(block)
		require.Len(t, indexes, users)
		last := indexes[users-1]
		tx := actionsHelpers.DecodePayloadTx(t, block, last)
		var err error
		switch fault {
		case BadSignature:
			tx, err = tx.WithSignature(env.Alice.L2.Signer(), make([]byte, 65))
		case NotEnoughBalance:
			key, keyErr := crypto.GenerateKey()
			require.NoError(t, keyErr)
			tx, err = types.SignTx(tx, env.Alice.L2.Signer(), key)
		default:
			t.Fatalf("unknown transaction fault %d", fault)
		}
		require.NoError(t, err)
		block.Transactions[last] = actionsHelpers.EncodeTx(t, tx)
		return block
	}))
	env.Batcher.ActL2ChannelClose(t)
	env.Batcher.ActL2BatchSubmit(t)

	// Include the batcher transaction.
	env.Miner.ActL1StartBlock(12)(t)
	env.Miner.ActL1IncludeTxByHash(env.Batcher.LastSubmitted.Hash())(t)
	env.Miner.ActL1EndBlock(t)
	env.Miner.ActL1SafeNext(t)
}

func runBadTxInBatchTest(gt *testing.T, testCfg *helpers.TestCfg[int64]) {
	t := actionsHelpers.NewDefaultTesting(gt)
	env := helpers.NewL2ProofEnv(t, testCfg, helpers.NewTestParams(), helpers.NewBatcherCfg())
	submitBadBatch(t, env, testCfg.Custom)

	// Instruct the sequencer to derive the L2 chain from the data on L1 that the batcher just posted.
	env.Sequencer.ActL1HeadSignal(t)
	env.Sequencer.ActL2PipelineFull(t)

	// Ensure the safe head has not advanced if pre-MantleArsia - the batch is invalid.
	// If post-mantlearsia, the block should be reduced to deposits only.
	l2SafeHead := env.Engine.SafeHeader(t)
	if !env.Sd.RollupCfg.IsMantleArsia(l2SafeHead.Time) {
		require.Equal(t, uint64(0), l2SafeHead.Number.Uint64())

		// Reset the batcher and submit a valid batch.
		env.Batcher.Reset()
		env.Batcher.ActSubmitAll(t)
		env.Miner.ActL1StartBlock(12)(t)
		env.Miner.ActL1IncludeTxByHash(env.Batcher.LastSubmitted.Hash())(t)
		env.Miner.ActL1EndBlock(t)
		env.Miner.ActL1SafeNext(t)

		// Instruct the sequencer to derive the L2 chain from the data on L1 that the batcher just posted.
		env.Sequencer.ActL1HeadSignal(t)
		env.Sequencer.ActL2PipelineFull(t)

		l1Head := env.Miner.L1Chain().CurrentBlock()
		require.Equal(t, uint64(2), l1Head.Number.Uint64())
	}

	// Ensure the safe head has advanced.
	l2SafeHead = env.Engine.SafeHeader(t)
	require.Equal(t, uint64(1), l2SafeHead.Number.Uint64())
	if env.Sd.RollupCfg.IsMantleArsia(l2SafeHead.Time) {
		require.Empty(t, env.Engine.UserReceipts(t, l2SafeHead.Hash()))
	}
}

// TestMantleRethInvalidBatch runs the verifier without ActionClient's synthetic
// invalid-attributes response. Enable it when qualifying an execution client.
func TestMantleRethInvalidBatch(gt *testing.T) {
	if os.Getenv("OP_E2E_RETH_INVALID_BATCH") != "true" {
		gt.Skip("set OP_E2E_RETH_INVALID_BATCH=true to check native Reth rejection and recovery")
	}
	for name, fault := range map[string]int64{"BadSignature": BadSignature, "NotEnoughBalance": NotEnoughBalance} {
		gt.Run(name, func(gt *testing.T) {
			t := actionsHelpers.NewDefaultTesting(gt)
			env := helpers.NewL2ProofEnv(t, &helpers.TestCfg[any]{Hardfork: helpers.MantleArsia}, helpers.NewTestParams(), helpers.NewBatcherCfg())
			submitBadBatch(t, env, fault)
			logger := testlog.Logger(t, log.LevelInfo)
			sd := env.Sd
			el := actionsHelpers.NewL2Engine(t, logger, sd.L2Cfg, e2eutils.WriteDefaultJWT(t))
			verifier := actionsHelpers.NewL2Verifier(t, logger, env.Miner.L1Client(t, sd.RollupCfg), env.Miner.BlobStore(),
				altda.Disabled, el.EngineClient(t, sd.RollupCfg), sd.RollupCfg, sd.L1Cfg.Config, sd.DependencySet, &sync.Config{}, safedb.Disabled)

			// Arsia must replace the invalid block with deposits only.
			verifier.ActL1HeadSignal(t)
			verifier.ActL2PipelineFull(t)
			safe := verifier.L2Safe()
			require.Equal(t, uint64(1), safe.Number)
			require.Len(t, el.UserReceipts(t, safe.Hash), 0, "invalid batch must drop every user transaction")

			// Build a valid successor on the sequencer's replacement block.
			env.Sequencer.ActL1HeadSignal(t)
			env.Sequencer.ActL2PipelineFull(t)
			require.Equal(t, env.Sequencer.L2Safe(), safe)
			env.Sequencer.ActL2EmptyBlock(t)
			env.BatchAndMine(t)
			verifier.ActL1HeadSignal(t)
			verifier.ActL2PipelineFull(t)
			require.Equal(t, uint64(2), verifier.L2Safe().Number)
			require.Equal(t, env.Sequencer.L2Unsafe(), verifier.L2Safe())
		})
	}
}

func runBadTxInBatch_ResubmitBadFirstFrame_Test(gt *testing.T, testCfg *helpers.TestCfg[int64]) {
	t := actionsHelpers.NewDefaultTesting(gt)
	env := helpers.NewL2ProofEnv(t, testCfg, helpers.NewTestParams(), helpers.NewBatcherCfg())

	// Build 2 blocks on L2 with 1 tx each.
	for i := 0; i < 2; i++ {
		env.Alice.L2.ActResetTxOpts(t)
		env.Alice.L2.ActSetTxToAddr(&env.Dp.Addresses.Bob)(t)
		env.Alice.L2.ActMakeTx(t)

		env.Sequencer.ActL2StartBlock(t)
		env.Engine.ActL2IncludeTx(env.Alice.Address())(t)
		env.Sequencer.ActL2EndBlock(t)
		env.Alice.L2.ActCheckReceiptStatusOfLastTx(true)(t)
	}

	// Corrupt the second block within the span batch.
	env.Batcher.ActL2BatchBuffer(t)
	submitInvalidLastTx(t, env, testCfg.Custom, 1)

	// Instruct the sequencer to derive the L2 chain from the data on L1 that the batcher just posted.
	env.Sequencer.ActL1HeadSignal(t)
	env.Sequencer.ActL2PipelineFull(t)

	// Ensure the safe head has not advanced if pre-MantleArsia - the batch is invalid.
	// If post-mantlearsia, the block should be reduced to deposits only.
	l2SafeHead := env.Engine.SafeHeader(t)
	if !env.Sd.RollupCfg.IsMantleArsia(l2SafeHead.Time) {
		require.Equal(t, uint64(0), l2SafeHead.Number.Uint64())

		// Reset the batcher and submit a valid batch.
		env.Batcher.Reset()
		env.Batcher.ActSubmitAll(t)
		env.Miner.ActL1StartBlock(12)(t)
		env.Miner.ActL1IncludeTxByHash(env.Batcher.LastSubmitted.Hash())(t)
		env.Miner.ActL1EndBlock(t)
		env.Miner.ActL1SafeNext(t)

		// Instruct the sequencer to derive the L2 chain from the data on L1 that the batcher just posted.
		env.Sequencer.ActL1HeadSignal(t)
		env.Sequencer.ActL2PipelineFull(t)

		l1Head := env.Miner.L1Chain().CurrentBlock()
		require.Equal(t, uint64(2), l1Head.Number.Uint64())
	}

	// Ensure the safe head has advanced.
	l2SafeHead = env.Engine.SafeHeader(t)
	require.Equal(t, uint64(2), l2SafeHead.Number.Uint64())

	//env.RunFaultProofProgramFromGenesis(t, l2SafeHead.Number.Uint64(), testCfg.CheckResult, testCfg.InputParams...)
}

func Test_ProgramAction_BadTxInBatch(gt *testing.T) {
	matrix := helpers.NewMatrix[int64]()
	defer matrix.Run(gt)

	matrix.AddDefaultTestCasesWithName(
		"BadSignature",
		BadSignature,
		helpers.NewForkMatrix(helpers.MantleArsia),
		runBadTxInBatchTest,
	)
	matrix.AddDefaultTestCasesWithName(
		"NotEnoughBalance",
		NotEnoughBalance,
		helpers.NewForkMatrix(helpers.MantleArsia),
		runBadTxInBatchTest,
	)
	matrix.AddDefaultTestCasesWithName(
		"ResubmitBadFirstFrame-BadSignature",
		BadSignature,
		helpers.NewForkMatrix(helpers.MantleArsia),
		runBadTxInBatch_ResubmitBadFirstFrame_Test,
	)
	matrix.AddDefaultTestCasesWithName(
		"ResubmitBadFirstFrame-NotEnoughBalance",
		NotEnoughBalance,
		helpers.NewForkMatrix(helpers.MantleArsia),
		runBadTxInBatch_ResubmitBadFirstFrame_Test,
	)
}
