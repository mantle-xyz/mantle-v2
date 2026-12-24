package helpers

import (
	"errors"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rpc"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/engineapi/test"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
)

func TestL2EngineAPI(gt *testing.T) {
	t := NewDefaultTesting(gt)
	jwtPath := e2eutils.WriteDefaultJWT(t)
	dp := e2eutils.MakeMantleDeployParams(t, DefaultRollupTestParams())
	sd := e2eutils.SetupMantleNormal(t, dp, DefaultAlloc)
	log := testlog.Logger(t, log.LevelDebug)
	genesisBlock := sd.L2Cfg.ToBlock()
	engine := NewL2Engine(t, log, sd.L2Cfg, jwtPath)

	l2Cl := engine.ActionClient(t, sd.RollupCfg)
	defer l2Cl.Close()

	ts := eth.Uint64Quantity(genesisBlock.Time() + sd.RollupCfg.BlockTime)
	// The action fixture rejects excessive block gas at FCU. A failed
	// replacement must leave the previous build available under its ID.
	rejectBuild := func(attrs *eth.PayloadAttributes) {
		t.Helper()
		result, err := l2Cl.ForkchoiceUpdate(t.Ctx(), &eth.ForkchoiceState{HeadBlockHash: genesisBlock.Hash()}, attrs)
		require.Nil(t, result)
		var rpcErr rpc.Error
		require.ErrorAs(t, err, &rpcErr)
		require.Equal(t, eth.InvalidPayloadAttributes, eth.ErrorCode(rpcErr.ErrorCode()))
	}

	// build two empty sibling blocks on genesis, differing in their fee recipient
	buildOnGenesis := func(feeRecipient common.Address) eth.PayloadInfo {
		attrs := test.PayloadAttributes(t, sd, genesisBlock.Header(), ts)
		attrs.SuggestedFeeRecipient = feeRecipient
		fcRes, err := l2Cl.ForkchoiceUpdate(t.Ctx(), &eth.ForkchoiceState{
			HeadBlockHash:      genesisBlock.Hash(),
			SafeBlockHash:      genesisBlock.Hash(),
			FinalizedBlockHash: genesisBlock.Hash(),
		}, attrs)
		require.NoError(t, err)
		require.Equal(t, eth.ExecutionValid, fcRes.PayloadStatus.Status)
		require.NotNil(t, fcRes.PayloadID, "building a block now")
		return eth.PayloadInfo{ID: *fcRes.PayloadID, Timestamp: uint64(ts)}
	}
	pending := buildOnGenesis(common.Address{'A'})
	invalidAttrs := test.PayloadAttributes(t, sd, genesisBlock.Header(), ts)
	overLimit := eth.Uint64Quantity(params.MaxGasLimit + 1)
	invalidAttrs.GasLimit = &overLimit
	rejectBuild(invalidAttrs)

	invalidAttrs = test.PayloadAttributes(t, sd, genesisBlock.Header(), ts)
	invalidAttrs.GasLimit = nil
	_, err := l2Cl.ForkchoiceUpdate(t.Ctx(), &eth.ForkchoiceState{HeadBlockHash: genesisBlock.Hash()}, invalidAttrs)
	var invalidParams rpc.Error
	require.ErrorAs(t, err, &invalidParams)
	require.Equal(t, -32602, invalidParams.ErrorCode())
	payloadA, err := l2Cl.GetPayload(t.Ctx(), pending)
	require.NoError(t, err)
	require.Equal(t, common.Address{'A'}, payloadA.ExecutionPayload.FeeRecipient)
	require.Len(t, payloadA.ExecutionPayload.Transactions, 1)
	payloadB, err := l2Cl.GetPayload(t.Ctx(), buildOnGenesis(common.Address{'B'}))
	require.NoError(t, err)
	require.NotEqual(t, payloadA.ExecutionPayload.BlockHash, payloadB.ExecutionPayload.BlockHash)
	require.Equal(t, genesisBlock.Hash(), engine.LatestHeader(t).Hash(), "built payloads are not canonical")

	invalid := *payloadA.ExecutionPayload
	invalid.BlockHash = common.Hash{}
	rejected, err := l2Cl.NewPayload(t.Ctx(), &invalid, payloadA.ParentBeaconBlockRoot)
	require.NoError(t, err)
	require.Equal(t, eth.ExecutionInvalid, rejected.Status)

	// apply the payload
	status, err := l2Cl.NewPayload(t.Ctx(), payloadA.ExecutionPayload, payloadA.ParentBeaconBlockRoot)
	require.NoError(t, err)
	require.Equal(t, eth.ExecutionValid, status.Status)
	require.Equal(t, genesisBlock.Hash(), engine.LatestHeader(t).Hash(), "processed payloads are not immediately canonical")

	// recognize the payload as canonical
	fcRes, err := l2Cl.ForkchoiceUpdate(t.Ctx(), &eth.ForkchoiceState{
		HeadBlockHash:      payloadA.ExecutionPayload.BlockHash,
		SafeBlockHash:      genesisBlock.Hash(),
		FinalizedBlockHash: genesisBlock.Hash(),
	}, nil)
	require.NoError(t, err)

	require.Equal(t, fcRes.PayloadStatus.Status, eth.ExecutionValid)
	require.Equal(t, payloadA.ExecutionPayload.BlockHash, engine.LatestHeader(t).Hash(), "now payload A is canonical")

	// apply the payload
	status, err = l2Cl.NewPayload(t.Ctx(), payloadB.ExecutionPayload, payloadB.ParentBeaconBlockRoot)
	require.NoError(t, err)
	require.Equal(t, status.Status, eth.ExecutionValid)
	require.Equal(t, payloadA.ExecutionPayload.BlockHash, engine.LatestHeader(t).Hash(), "processed payloads are not immediately canonical")

	// reorg block A in favor of block B
	fcRes, err = l2Cl.ForkchoiceUpdate(t.Ctx(), &eth.ForkchoiceState{
		HeadBlockHash:      payloadB.ExecutionPayload.BlockHash,
		SafeBlockHash:      genesisBlock.Hash(),
		FinalizedBlockHash: genesisBlock.Hash(),
	}, nil)
	require.NoError(t, err)
	require.Equal(t, fcRes.PayloadStatus.Status, eth.ExecutionValid)
	require.Equal(t, payloadB.ExecutionPayload.BlockHash, engine.LatestHeader(t).Hash(), "now payload B is canonical")
}

func TestL2EngineAPIBlockBuilding(gt *testing.T) {
	t := NewDefaultTesting(gt)
	jwtPath := e2eutils.WriteDefaultJWT(t)
	dp := e2eutils.MakeMantleDeployParams(t, DefaultRollupTestParams())
	// Keep Limb's intrinsic gas at params.TxGas and budget separately for the L1 fee.
	dp.DeployConfig.GasPriceOracleTokenRatio = 1
	sd := e2eutils.SetupMantleNormal(t, dp, DefaultAlloc)
	log := testlog.Logger(t, log.LevelDebug)
	genesisBlock := sd.L2Cfg.ToBlock()
	engine := NewL2Engine(t, log, sd.L2Cfg, jwtPath)
	l2Cl := engine.ActionClient(t, sd.RollupCfg)
	defer l2Cl.Close()

	cl := engine.EthClient()
	signer := optypes.NewIsthmusSigner(sd.RollupCfg.L2ChainID)

	// send a tx to the miner
	tx := types.MustSignNewTx(dp.Secrets.Alice, signer, &types.DynamicFeeTx{
		ChainID:   sd.L2Cfg.Config.ChainID,
		Nonce:     0,
		GasTipCap: big.NewInt(2 * params.GWei),
		GasFeeCap: new(big.Int).Add(engine.LatestHeader(t).BaseFee, big.NewInt(2*params.GWei)),
		Gas:       params.TxGas + 5_000, // Same L1 fee allowance as the Mantle sequencer test.
		To:        &dp.Addresses.Bob,
		Value:     e2eutils.Ether(2),
	})
	require.NoError(gt, cl.SendTransaction(t.Ctx(), tx))

	buildBlock := func(includeAlice bool) {
		parent := engine.LatestHeader(t)
		nextBlockTime := eth.Uint64Quantity(parent.Time + sd.RollupCfg.BlockTime)
		attrs := test.PayloadAttributes(t, sd, parent, nextBlockTime)
		attrs.SuggestedFeeRecipient = common.Address{'C'}
		attrs.NoTxPool = false

		// Now let's ask the engine to build a block
		fcRes, err := l2Cl.ForkchoiceUpdate(t.Ctx(), &eth.ForkchoiceState{
			HeadBlockHash:      parent.Hash(),
			SafeBlockHash:      genesisBlock.Hash(),
			FinalizedBlockHash: genesisBlock.Hash(),
		}, attrs)
		require.NoError(t, err)
		require.Equal(t, fcRes.PayloadStatus.Status, eth.ExecutionValid)
		require.NotNil(t, fcRes.PayloadID, "building a block now")

		if includeAlice {
			engine.ActL2IncludeTx(dp.Addresses.Alice)(t)
		}

		envelope, err := l2Cl.GetPayload(t.Ctx(), eth.PayloadInfo{ID: *fcRes.PayloadID, Timestamp: uint64(nextBlockTime)})
		require.NoError(t, err)
		payload := envelope.ExecutionPayload
		if includeAlice {
			require.Len(t, payload.Transactions, 2)
			require.Equal(t, tx.Hash(), crypto.Keccak256Hash(payload.Transactions[1]))
		} else {
			require.Len(t, payload.Transactions, 1, "only the L1-info deposit")
		}
		require.Equal(t, attrs.Transactions[0], payload.Transactions[0])
		require.Equal(t, parent.Hash(), payload.ParentHash, "block builds on parent block")

		// apply the payload
		status, err := l2Cl.NewPayload(t.Ctx(), payload, envelope.ParentBeaconBlockRoot)
		require.NoError(t, err)
		require.Equal(t, status.Status, eth.ExecutionValid)
		require.Equal(t, parent.Hash(), engine.LatestHeader(t).Hash(), "processed payloads are not immediately canonical")

		// recognize the payload as canonical
		fcRes, err = l2Cl.ForkchoiceUpdate(t.Ctx(), &eth.ForkchoiceState{
			HeadBlockHash:      payload.BlockHash,
			SafeBlockHash:      genesisBlock.Hash(),
			FinalizedBlockHash: genesisBlock.Hash(),
		}, nil)
		require.NoError(t, err)
		require.Equal(t, fcRes.PayloadStatus.Status, eth.ExecutionValid)
		require.Equal(t, payload.BlockHash, engine.LatestHeader(t).Hash(), "now payload is canonical")
		receipts := engine.UserReceipts(t, payload.BlockHash)
		if includeAlice {
			require.Len(t, receipts, 1)
			require.Equal(t, tx.Hash(), receipts[0].TxHash)
			// A batch modifier can replace a transaction without changing the cached payload.
			cached, err := engine.SourceClient().PayloadByHash(t.Ctx(), payload.BlockHash)
			require.NoError(t, err)
			modified := copyPayload(cached.ExecutionPayload)
			indexes := PayloadUserTxIndexes(modified)
			require.Equal(t, []int{1}, indexes)
			modified.Transactions[indexes[0]] = nil
			require.Equal(t, tx.Hash(), DecodePayloadTx(t, cached.ExecutionPayload, 1).Hash())
		} else {
			require.Empty(t, receipts)
		}
	}
	buildBlock(false)
	buildBlock(true)
	buildBlock(false)
	require.Equal(t, uint64(3), engine.LatestHeader(t).Number.Uint64(), "built 3 blocks")
}

func TestL2EngineAPIFail(gt *testing.T) {
	t := NewDefaultTesting(gt)
	jwtPath := e2eutils.WriteDefaultJWT(t)
	dp := e2eutils.MakeMantleDeployParams(t, DefaultRollupTestParams())
	sd := e2eutils.SetupMantleNormal(t, dp, DefaultAlloc)
	log := testlog.Logger(t, log.LevelDebug)
	engine := NewL2Engine(t, log, sd.L2Cfg, jwtPath)
	// mock an RPC failure
	mockErr := errors.New("mock L2 RPC error")
	engine.ActL2RPCFail(t, mockErr)
	require.Equal(t, sd.L2Cfg.ToBlock().Hash(), engine.LatestHeader(t).Hash())
	direct, err := engine.SourceClient().InfoByLabel(t.Ctx(), eth.Unsafe)
	require.NoError(t, err)
	require.Equal(t, sd.L2Cfg.ToBlock().Hash(), direct.Hash())
	// check RPC failure
	l2Cl, err := sources.NewL2Client(engine.RPCClient(), log, nil, sources.L2ClientDefaultConfig(sd.RollupCfg, false))
	require.NoError(t, err)
	defer l2Cl.Close()
	_, err = l2Cl.InfoByLabel(t.Ctx(), eth.Unsafe)
	require.ErrorIs(t, err, mockErr)
	head, err := l2Cl.InfoByLabel(t.Ctx(), eth.Unsafe)
	require.NoError(t, err)
	require.Equal(gt, sd.L2Cfg.ToBlock().Hash(), head.Hash(), "expecting engine to start at genesis")
}
