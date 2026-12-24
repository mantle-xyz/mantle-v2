package test

import (
	"context"
	_ "embed"
	"encoding/json"
	"math/big"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/ethereum-optimism/optimism/op-core/fees"
	"github.com/ethereum-optimism/optimism/op-core/predeploys"
	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-e2e/config"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/reth"
	"github.com/ethereum-optimism/optimism/op-e2e/mantlebindings"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
)

const rethTokenRatio = 4000

func mantleEngineSetup(t *testing.T, arsia bool) (*e2eutils.DeployParams, *e2eutils.SetupData) {
	t.Helper()
	t.Setenv("OP_E2E_USE_MANTLE_LIMB", "true")
	t.Setenv("OP_E2E_USE_MANTLE_ARSIA", strconv.FormatBool(arsia))
	dp := e2eutils.MakeMantleDeployParams(t, &e2eutils.TestParams{
		MaxSequencerDrift:   40,
		SequencerWindowSize: 120,
		ChannelTimeout:      120,
		L1BlockTime:         15,
		AllocType:           config.DefaultAllocType,
	})
	dp.DeployConfig.GasPriceOracleTokenRatio = rethTokenRatio
	dp.DeployConfig.L2GenesisBlockGasLimit = gasLimit
	sd := e2eutils.SetupMantleNormal(t, dp, &e2eutils.AllocParams{PrefundTestUsers: true})
	require.True(t, sd.RollupCfg.IsMantleLimb(sd.L2Cfg.Timestamp))
	require.Equal(t, arsia, sd.RollupCfg.IsIsthmus(sd.L2Cfg.Timestamp))
	return dp, sd
}

func TestMantleRethEngineAPI(t *testing.T) {
	for _, fork := range []string{"Limb", "Arsia"} {
		t.Run(fork, func(t *testing.T) {
			dp, sd := mantleEngineSetup(t, fork == "Arsia")
			runEngineAPITests(t, sd, func(t *testing.T) *sources.EngineClient {
				api, _ := startReth(t, sd)
				return api
			})

			t.Run("RejectInvalidBlockHash", func(t *testing.T) {
				api, _ := startReth(t, sd)
				h := newEngineHelper(t, sd, api)
				genesis := h.header(eth.Unsafe)
				envelope := h.buildPayload(genesis, eth.Uint64Quantity(genesis.Time+sd.RollupCfg.BlockTime))
				envelope.ExecutionPayload.BlockHash = common.Hash{}
				result, err := h.callNewPayload(envelope)
				require.NoError(t, err)
				require.Equal(t, eth.ExecutionInvalid, result.Status)
				require.NotNil(t, result.ValidationError)
				require.Contains(t, *result.ValidationError, "block hash mismatch")
				require.Equal(t, genesis.Hash(), h.headHash())
			})

			// Exercise the wire behavior separately from the synchronous
			// invalid-attributes error exposed by the action client.
			t.Run("InvalidBatchTransactions", func(t *testing.T) {
				api, _ := startReth(t, sd)
				h := newEngineHelper(t, sd, api)
				genesis := h.header(eth.Unsafe)
				ts := eth.Uint64Quantity(genesis.Time + sd.RollupCfg.BlockTime)
				signer := optypes.NewIsthmusSigner(sd.RollupCfg.L2ChainID)
				key, err := crypto.GenerateKey()
				require.NoError(t, err)
				tx := types.NewTx(&types.DynamicFeeTx{ChainID: sd.RollupCfg.L2ChainID, Gas: 1_000_000, GasFeeCap: new(big.Int).Add(genesis.BaseFee, big.NewInt(params.GWei)), GasTipCap: big.NewInt(params.GWei), To: &dp.Addresses.Bob, Value: big.NewInt(1)})
				build := func(tx *types.Transaction) (*eth.ExecutionPayloadEnvelope, error) {
					t.Helper()
					raw, err := tx.MarshalBinary()
					require.NoError(t, err)
					fc, err := h.tryBuild(genesis, ts, gasLimit, raw)
					require.NoError(t, err)
					require.Equal(t, eth.ExecutionValid, fc.PayloadStatus.Status)
					require.NotNil(t, fc.PayloadID)
					return api.GetPayload(h.ctx, eth.PayloadInfo{ID: *fc.PayloadID, Timestamp: uint64(ts)})
				}
				// Unsigned transaction. A failed asynchronous job has no payload.
				_, err = build(tx)
				var rpcErr rpc.Error
				require.ErrorAs(t, err, &rpcErr)
				require.Equal(t, eth.UnknownPayload, eth.ErrorCode(rpcErr.ErrorCode()))
				// Valid signature, unfunded sender. Only L1-info is returned.
				signed, err := types.SignTx(tx, signer, key)
				require.NoError(t, err)
				env, err := build(signed)
				require.NoError(t, err)
				require.Equal(t, PayloadAttributes(t, sd, genesis, ts).Transactions, env.ExecutionPayload.Transactions)
				require.Equal(t, genesis.Hash(), h.headHash())
			})
			t.Run("RejectRequiredTransactionAboveBlockGasLimit", func(t *testing.T) {
				api, _ := startReth(t, sd)
				h := newEngineHelper(t, sd, api)
				genesis := h.header(eth.Unsafe)
				ts := eth.Uint64Quantity(genesis.Time + sd.RollupCfg.BlockTime)
				to := common.Address{2}
				dep := &optypes.DepositTx{From: common.Address{1}, To: &to, Gas: uint64(gasLimit) + 1}
				tx, err := dep.MarshalBinary()
				require.NoError(t, err)
				// Reth starts an asynchronous job. The failed build has no payload.
				fc, err := h.tryBuild(genesis, ts, gasLimit, tx)
				require.NoError(t, err)
				require.Equal(t, eth.ExecutionValid, fc.PayloadStatus.Status)
				require.NotNil(t, fc.PayloadID)
				got, err := api.GetPayload(h.ctx, eth.PayloadInfo{ID: *fc.PayloadID, Timestamp: uint64(ts)})
				require.Nil(t, got)
				var rpcErr rpc.Error
				require.ErrorAs(t, err, &rpcErr)
				require.Equal(t, eth.UnknownPayload, eth.ErrorCode(rpcErr.ErrorCode()))
				require.Equal(t, genesis.Hash(), h.headHash())
				// Only change the deposit gas to rule out an unrelated build failure.
				dep.Gas = 50_000
				tx, err = dep.MarshalBinary()
				require.NoError(t, err)
				h.addBlock(tx)
			})
		})
	}
}

// TestMantleRethActionGenesis runs the action fixture against a full node.
// All transactions are fixed before FCU. No single-step engine is needed.
func TestMantleRethActionGenesis(t *testing.T) {
	for _, fork := range []string{"Limb", "Arsia"} {
		t.Run(fork, func(t *testing.T) {
			dp, sd := mantleEngineSetup(t, fork == "Arsia")
			api, user := startReth(t, sd)
			h := newEngineHelper(t, sd, api)
			h.addBlock() // L1 info only
			sender := common.Address{1}
			h.checkTransfers(dp, user, sender)
			h.checkDeposits(user, sender)
			if fork == "Arsia" {
				t.Run("L1Fee", func(t *testing.T) { checkArsiaFee(t, user) })
			}
			t.Run("Precompiles", func(t *testing.T) { checkPrecompiles(t, user) })
		})
	}
}

func (h *testHelper) checkTransfers(dp *e2eutils.DeployParams, user *ethclient.Client, sender common.Address) {
	t, api := h.t, h.engine
	t.Helper()
	parentHeader := h.header(eth.Unsafe)
	before, err := api.BalanceAt(h.ctx, dp.Addresses.Bob, nil)
	require.NoError(t, err)
	deposit := &optypes.DepositTx{
		SourceHash: common.Hash{1},
		From:       sender,
		To:         &dp.Addresses.Bob,
		Mint:       big.NewInt(1),
		Value:      big.NewInt(1),
		Gas:        uint64(gasLimit) - 1_000_000,
		EthTxValue: new(big.Int),
	}
	dep, err := deposit.MarshalBinary()
	require.NoError(t, err)
	tip := big.NewInt(2 * params.GWei)
	// The pure Go signer expects geth's curve instance, which can differ from hdwallet's.
	alice, err := crypto.ToECDSA(crypto.FromECDSA(dp.Secrets.Alice))
	require.NoError(t, err)
	sign := func(nonce, gas uint64) *types.Transaction {
		t.Helper()
		tx, err := types.SignNewTx(alice, types.LatestSignerForChainID(h.sd.RollupCfg.L2ChainID), &types.DynamicFeeTx{
			ChainID:   h.sd.RollupCfg.L2ChainID,
			Nonce:     nonce,
			GasTipCap: tip,
			GasFeeCap: new(big.Int).Add(tip, parentHeader.BaseFee),
			Gas:       gas,
			To:        &dp.Addresses.Bob,
			Value:     e2eutils.Ether(2),
		})
		require.NoError(t, err)
		return tx
	}
	// The two gas limits sum to more than a full block. The transfer
	// fits because the deposit only consumes the gas it actually uses.
	tx := sign(0, 1_000_001)
	raw, err := tx.MarshalBinary()
	require.NoError(t, err)
	block := h.addBlock(dep, raw)
	imported, err := api.PayloadByHash(h.ctx, block.BlockHash)
	require.NoError(t, err)
	require.Equal(t, block.Transactions, imported.ExecutionPayload.Transactions)
	require.Equal(t, &types.Withdrawals{}, block.Withdrawals)
	require.Equal(t, &common.Hash{}, imported.ParentBeaconBlockRoot)
	receipts, err := sources.FetchL2BlockReceipts(h.ctx, api.L2Client.RPC(), imported.ExecutionPayload)
	require.NoError(t, err)
	require.Len(t, receipts, 3)
	for _, receipt := range receipts {
		require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
	}
	info, err := optypes.UnmarshalDepositTx(block.Transactions[0])
	require.NoError(t, err)
	require.Positive(t, receipts[0].GasUsed)
	require.Less(t, receipts[0].GasUsed, info.Gas)
	require.Equal(t, deposit.Hash(), receipts[1].TxHash)
	require.Equal(t, uint64(params.TxGas), receipts[1].GasUsed)
	balance, err := api.BalanceAt(h.ctx, deposit.From, nil)
	require.NoError(t, err)
	require.Zero(t, balance.Sign(), "unused deposit gas must not credit the sender")
	require.NotNil(t, receipts[1].DepositNonce)
	require.Zero(t, *receipts[1].DepositNonce)
	require.Equal(t, tx.Hash(), receipts[2].TxHash)
	require.Equal(t, big.NewInt(rethTokenRatio), receipts[2].TokenRatio)

	after, err := api.BalanceAt(h.ctx, dp.Addresses.Bob, nil)
	require.NoError(t, err)
	require.Equal(t, new(big.Int).Add(tx.Value(), deposit.Value), new(big.Int).Sub(after, before))
	h.checkParentState(dp.Addresses.Alice, parentHeader, block)

	// The pool reserves 1M gas for L1 info even if the block is empty.
	// Test just over that threshold as well as the full block limit.
	for _, gas := range []uint64{uint64(gasLimit) - 1_000_000 + 1, uint64(gasLimit)} {
		err := user.SendTransaction(h.ctx, sign(1, gas))
		require.ErrorContains(t, err, "exceeds block gas limit", "transaction gas %d", gas)
	}
}

// The sender spent its mint in the previous block. A failed deposit still
// consumes a nonce, so the following CREATE must use nonce two.
func (h *testHelper) checkDeposits(user *ethclient.Client, sender common.Address) {
	t, api := h.t, h.engine
	t.Helper()
	failed := &optypes.DepositTx{
		SourceHash: common.Hash{2}, From: sender, To: &sender, Value: big.NewInt(1), Gas: 50_000,
	}
	create := &optypes.DepositTx{
		SourceHash: common.Hash{3}, From: sender, Mint: big.NewInt(42), Value: big.NewInt(42),
		Gas: 100_000,
		// PUSH0 PUSH0 TSTORE, then LOG0 with no data.
		Data: []byte{0x5f, 0x5f, 0x5d, 0x5f, 0x5f, 0xa0, 0x00},
	}
	system := &optypes.DepositTx{
		SourceHash: common.Hash{4}, From: sender, To: &sender, Value: new(big.Int),
		Gas: 50_000, IsSystemTransaction: true,
	}
	encode := func(dep *optypes.DepositTx) eth.Data {
		t.Helper()
		raw, err := dep.MarshalBinary()
		require.NoError(t, err)
		return raw
	}
	block := h.addBlock(encode(failed), encode(create), encode(system))
	receipts, err := sources.FetchL2BlockReceipts(h.ctx, api.L2Client.RPC(), block)
	require.NoError(t, err)
	require.Len(t, receipts, 4)
	require.Equal(t, failed.Hash(), receipts[1].TxHash)
	require.Equal(t, types.ReceiptStatusFailed, receipts[1].Status)
	require.Equal(t, create.Hash(), receipts[2].TxHash)
	require.Equal(t, types.ReceiptStatusSuccessful, receipts[2].Status)
	require.Equal(t, system.Hash(), receipts[3].TxHash)
	require.Equal(t, types.ReceiptStatusFailed, receipts[3].Status)
	for i, receipt := range receipts[1:] {
		require.NotNil(t, receipt.DepositNonce)
		require.Equal(t, uint64(i+1), *receipt.DepositNonce)
	}
	addr := crypto.CreateAddress(sender, 2)
	require.Equal(t, addr, receipts[2].ContractAddress)
	balance, err := api.BalanceAt(h.ctx, addr, nil)
	require.NoError(t, err)
	require.Equal(t, create.Value, balance)
	logs, err := user.FilterLogs(h.ctx, ethereum.FilterQuery{BlockHash: &block.BlockHash, Addresses: []common.Address{addr}})
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Equal(t, create.Hash(), logs[0].TxHash)

	var tx struct {
		Hash  common.Hash
		Nonce hexutil.Uint64
	}
	require.NoError(t, api.L2Client.RPC().CallContext(h.ctx, &tx, "eth_getTransactionByHash", create.Hash()))
	require.Equal(t, create.Hash(), tx.Hash)
	require.Equal(t, hexutil.Uint64(2), tx.Nonce)
}

// EIP-2537 test vectors from https://eips.ethereum.org/assets/eip-2537/test-vectors/.
//
//go:embed testdata/eip2537.json
var blsTestVectors []byte

func checkPrecompiles(t *testing.T, user *ethclient.Client) {
	// RIP-7212 is already active at Limb. Fixture from
	// https://gist.github.com/ulerdogan/8f1714895e23a54147fc529ea30517eb
	input := common.FromHex("4cee90eb86eaa050036147a12d49004b6b9c72bd725d39d4785011fe190f0b4da73bd4903f0ce3b639bbbf6e8e80d16931ff4bcf5993d58468e8fb19086e8cac36dbcd03009df8c59286b162af3bd7fcc0450c9aa81be5d10d312af6c66b1d604aebd3099c618202fcfe16ae7770b0c49ab5eadf74b754204a3bb6060e44eff37618b065f9832de4ca6ca971a7a1adc826d0f7c00181a5fb2ddf79ae00b4e10e")
	p256 := common.HexToAddress("0x100")
	result, err := user.CallContract(t.Context(), ethereum.CallMsg{To: &p256, Data: input}, nil)
	require.NoError(t, err)
	require.Equal(t, common.LeftPadBytes([]byte{1}, 32), result)
	result, err = user.CallContract(t.Context(), ethereum.CallMsg{To: &p256, Data: []byte{0}}, nil)
	require.NoError(t, err)
	require.Empty(t, result)

	// Mantle activates the Prague BLS precompiles at Skadi, before Arsia.
	var vectors []struct {
		Name                   string
		Address                common.Address
		Input, Output, Invalid hexutil.Bytes
	}
	require.NoError(t, json.Unmarshal(blsTestVectors, &vectors))
	require.Len(t, vectors, 7)
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			out, err := user.CallContract(t.Context(), ethereum.CallMsg{To: &v.Address, Data: v.Input}, nil)
			require.NoError(t, err)
			require.Equal(t, []byte(v.Output), out)
			_, err = user.CallContract(t.Context(), ethereum.CallMsg{To: &v.Address, Data: v.Invalid}, nil)
			var rpcErr rpc.Error
			require.ErrorAs(t, err, &rpcErr)
			require.Equal(t, -32003, rpcErr.ErrorCode(), "Reth must reject invalid BLS input")
			require.ErrorContains(t, err, "Precompile")
		})
	}
}

func checkArsiaFee(t *testing.T, user *ethclient.Client) {
	gpo, err := mantlebindings.NewGasPriceOracleCaller(predeploys.GasPriceOracleAddr, user)
	require.NoError(t, err)
	opts := &bind.CallOpts{Context: t.Context()}
	active, err := gpo.IsArsia(opts)
	require.NoError(t, err)
	require.True(t, active)
	ratio, err := gpo.TokenRatio(opts)
	require.NoError(t, err)
	require.Equal(t, big.NewInt(rethTokenRatio), ratio)
	base, err := gpo.L1BaseFee(opts)
	require.NoError(t, err)
	require.Positive(t, base.Sign())
	blob, err := gpo.BlobBaseFee(opts)
	require.NoError(t, err)
	require.Positive(t, blob.Sign())
	baseScalar, err := gpo.BaseFeeScalar(opts)
	require.NoError(t, err)
	require.Positive(t, baseScalar)
	blobScalar, err := gpo.BlobBaseFeeScalar(opts)
	require.NoError(t, err)
	require.Zero(t, blobScalar)
	cost := fees.NewL1CostFuncFjord(base, blob, big.NewInt(int64(baseScalar)), big.NewInt(int64(blobScalar)))

	// GasPriceOracle prices unsigned bytes before token conversion. Adding
	// the 68 signature bytes puts the two ascending inputs on either side
	// of the Fjord minimum (170 and 171 compressed bytes).
	data := make([]byte, 256)
	for i := range data {
		data[i] = byte(i)
	}
	for _, input := range [][]byte{nil, make([]byte, 256), data[:98], data[:99], data} {
		want, err := gpo.GetL1Fee(opts, input)
		require.NoError(t, err)
		cd := fees.NewRollupCostData(input)
		cd.FastLzSize += 68
		got, _ := cost(cd)
		require.Equal(t, want, got, "input length %d", len(input))
	}
}

func (h *testHelper) checkParentState(sender common.Address, parent *types.Header, block *eth.ExecutionPayload) {
	t, api := h.t, h.engine
	t.Helper()
	// A proof at the parent must still have nonce zero after the transfer.
	nonce, err := api.NonceAt(t.Context(), sender, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(1), nonce)
	proof, err := api.GetProof(t.Context(), sender, []common.Hash{}, parent.Hash().String())
	require.NoError(t, err)
	require.NoError(t, proof.Verify(parent.Root))
	require.Zero(t, proof.Nonce)

	// Replay the child using the same debug_executePayload request as Kona.
	// The witness must include the verified pre-state path for the sender.
	attrs := PayloadAttributes(t, h.sd, parent, block.Timestamp)
	attrs.GasLimit = &block.GasLimit
	attrs.Transactions = block.Transactions
	witness, err := api.PayloadExecutionWitness(t.Context(), parent.Hash(), *attrs)
	require.NoError(t, err)
	require.NotEmpty(t, witness.Codes)
	require.Subset(t, witness.State, proof.AccountProof)

	// Limb reads the message passer root from a proof, Arsia from the header.
	proof, err = api.GetProof(t.Context(), predeploys.L2ToL1MessagePasserAddr, []common.Hash{}, parent.Hash().String())
	require.NoError(t, err)
	require.NoError(t, proof.Verify(parent.Root))
	require.Equal(t, &proof.StorageHash, parent.WithdrawalsHash)
	out, err := api.OutputV0AtBlock(t.Context(), parent.Hash())
	require.NoError(t, err)
	require.Equal(t, &eth.OutputV0{
		StateRoot:                eth.Bytes32(parent.Root),
		MessagePasserStorageRoot: eth.Bytes32(proof.StorageHash),
		BlockHash:                parent.Hash(),
	}, out)
}

func startReth(t *testing.T, sd *e2eutils.SetupData) (*sources.EngineClient, *ethclient.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	lgr := testlog.Logger(t, log.LevelWarn)
	jwt := e2eutils.WriteDefaultJWT(t)
	n, err := reth.InitL2(ctx, lgr, "action", sd.L2Cfg, jwt, reth.Config{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, n.Close()) })

	auth, user, err := n.Dial(ctx, lgr, jwt)
	require.NoError(t, err)
	t.Cleanup(auth.Close)
	t.Cleanup(user.Close)
	l2, err := sources.NewL2Client(client.NewBaseRPCClient(user.Client()), lgr, nil, sources.L2ClientDefaultConfig(sd.RollupCfg, false))
	require.NoError(t, err)
	return &sources.EngineClient{L2Client: l2, EngineAPIClient: sources.NewEngineAPIClient(auth, lgr, sd.RollupCfg)}, user
}
