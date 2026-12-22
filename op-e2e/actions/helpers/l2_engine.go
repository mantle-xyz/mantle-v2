package helpers

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rpc"

	opgenesis "github.com/ethereum-optimism/optimism/op-core/genesis"
	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/reth"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/endpoint"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/retry"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum-optimism/optimism/op-service/testutils"
)

// L2Engine owns a private Mantle Reth node. Actions run synchronously and
// select transactions between the sequencer's forkchoice update and getPayload.
type L2Engine struct {
	log       log.Logger
	node      *reth.Instance
	auth      client.RPC
	ethCl     *ethclient.Client
	sourceCl  *sources.EthClient
	build     *payloadBuild
	FailL2RPC func(call []rpc.BatchElem) error
}

func NewL2Engine(t Testing, logger log.Logger, genesis *opgenesis.Genesis, jwtPath string) *L2Engine {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Ctx(), 45*time.Second)
	defer cancel()
	n, err := reth.InitL2(ctx, logger, "action", genesis, jwtPath, reth.Config{DataDir: t.TempDir(), ActionTxPool: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, n.Close()) })
	auth, user, err := n.Dial(ctx, logger, jwtPath)
	require.NoError(t, err)
	t.Cleanup(auth.Close)
	t.Cleanup(user.Close)
	src, err := sources.NewEthClient(client.NewBaseRPCClient(user.Client()), logger, nil, sources.DefaultEthClientConfig(10))
	require.NoError(t, err)
	return &L2Engine{log: logger, node: n, auth: auth, ethCl: user, sourceCl: src}
}

func (e *L2Engine) Close() error { return e.node.Close() }
func (e *L2Engine) HTTPEndpoint() string {
	return endpoint.SelectRPC(endpoint.PreferHttpRPC, e.node.UserRPC())
}
func (e *L2Engine) EthClient() *ethclient.Client     { return e.ethCl }
func (e *L2Engine) SourceClient() *sources.EthClient { return e.sourceCl }
func (e *L2Engine) GethClient() *gethclient.Client   { return gethclient.New(e.ethCl.Client()) }

// actionRPC keeps the existing rollup client's engine and eth calls on
// separate endpoints. The fixture owns both connections across clients.
type actionRPC struct {
	client.RPC
	auth client.RPC
}

func (a actionRPC) Close() {}
func (a actionRPC) CallContext(ctx context.Context, result any, method string, args ...any) error {
	if strings.HasPrefix(method, "engine_") {
		return a.auth.CallContext(ctx, result, method, args...)
	}
	return a.RPC.CallContext(ctx, result, method, args...)
}

func (e *L2Engine) RPCClient() client.RPC {
	return testutils.RPCErrFaker{
		RPC: actionRPC{RPC: e.sourceCl.RPC(), auth: e.auth},
		ErrFn: func(call []rpc.BatchElem) error {
			if e.FailL2RPC == nil {
				return nil
			}
			return e.FailL2RPC(call)
		},
	}
}

func (e *L2Engine) EngineClient(t Testing, cfg *rollup.Config) *sources.EngineClient {
	cl, err := sources.NewEngineClient(e.RPCClient(), e.log, nil, sources.EngineClientDefaultConfig(cfg))
	require.NoError(t, err)
	return cl
}

// ActionClient adapts Reth to the synchronous build contract used by
// sequencers and verifiers in actions. EngineClient stays unmodified for
// callers which need the actual wire behavior.
func (e *L2Engine) ActionClient(t Testing, cfg *rollup.Config) *ActionClient {
	return &ActionClient{EngineClient: e.EngineClient(t, cfg), engine: e, signer: optypes.NewIsthmusSigner(cfg.L2ChainID)}
}

// LatestHeader returns the current unsafe (canonical head) L2 header, read over the eth RPC.
func (e *L2Engine) LatestHeader(t Testing) *types.Header {
	return e.headerByLabel(t, rpc.LatestBlockNumber)
}

// SafeHeader returns the current safe L2 header.
func (e *L2Engine) SafeHeader(t Testing) *types.Header {
	return e.headerByLabel(t, rpc.SafeBlockNumber)
}

// FinalizedHeader returns the current finalized L2 header.
func (e *L2Engine) FinalizedHeader(t Testing) *types.Header {
	return e.headerByLabel(t, rpc.FinalizedBlockNumber)
}

func (e *L2Engine) headerByLabel(t Testing, label rpc.BlockNumber) *types.Header {
	h, err := e.EthClient().HeaderByNumber(t.Ctx(), big.NewInt(int64(label)))
	require.NoError(t, err, "header at %s", label)
	return h
}

// UserReceipts validates the whole block before dropping deposits, preserving transaction order.
func (e *L2Engine) UserReceipts(t Testing, hash common.Hash) []*optypes.Receipt {
	t.Helper()
	envelope, err := e.sourceCl.PayloadByHash(t.Ctx(), hash)
	require.NoError(t, err)
	payload := envelope.ExecutionPayload
	receipts, err := sources.FetchL2BlockReceipts(t.Ctx(), e.sourceCl.RPC(), payload)
	require.NoError(t, err)
	var users []*optypes.Receipt
	for i, tx := range payload.Transactions {
		if !optypes.IsDepositTxBytes(tx) {
			users = append(users, receipts[i])
		}
	}
	return users
}

// HeaderByHash returns the L2 header with the given hash over the eth RPC.
func (e *L2Engine) HeaderByHash(t Testing, hash common.Hash) *types.Header {
	h, err := e.EthClient().HeaderByHash(t.Ctx(), hash)
	require.NoError(t, err, "header %s", hash)
	return h
}

// HeaderByNumber returns the canonical L2 header at height n over the eth RPC.
func (e *L2Engine) HeaderByNumber(t Testing, n uint64) *types.Header {
	h, err := e.EthClient().HeaderByNumber(t.Ctx(), new(big.Int).SetUint64(n))
	require.NoError(t, err, "header %d", n)
	return h
}

// ActL2RPCFail makes the next L2 RPC request fail with given error
func (e *L2Engine) ActL2RPCFail(t Testing, err error) {
	if e.FailL2RPC != nil { // already set to fail?
		t.InvalidAction("already set a mock L2 rpc error")
		return
	}
	e.FailL2RPC = func(call []rpc.BatchElem) error {
		e.FailL2RPC = nil
		return err
	}
}

// ActionClient exposes one build at a time, like the action sequencer.
// The original ID stays with op-node. Each changed transaction list gets
// its own Reth payload ID and is executed against the same parent.
type ActionClient struct {
	*sources.EngineClient
	engine *L2Engine
	signer types.Signer
}

type payloadBuild struct {
	client      *sources.EngineClient
	state       eth.ForkchoiceState
	attrs       eth.PayloadAttributes
	info        eth.PayloadInfo
	forcedEmpty bool
	nextNonce   map[common.Address]uint64
	payload     *eth.ExecutionPayloadEnvelope
}

func (c *ActionClient) ForkchoiceUpdate(ctx context.Context, state *eth.ForkchoiceState, attrs *eth.PayloadAttributes) (*eth.ForkchoiceUpdatedResult, error) {
	if attrs == nil {
		return c.EngineClient.ForkchoiceUpdate(ctx, state, nil)
	}
	// Retain the old fixture's block limit check until the EL agrees on the bound.
	if attrs.GasLimit != nil && uint64(*attrs.GasLimit) > params.MaxGasLimit {
		return nil, eth.InputError{Code: eth.InvalidPayloadAttributes, Inner: fmt.Errorf("gas limit %d exceeds %d", *attrs.GasLimit, params.MaxGasLimit)}
	}
	// Reth can accept a build and fail it asynchronously on a bad
	// signature. Never infer an invalid batch from an unknown payload ID.
	derived := attrs.NoTxPool && !attrs.IsDepositsOnly()
	if derived {
		for i, raw := range attrs.Transactions {
			if optypes.IsDepositTxBytes(raw) {
				continue
			}
			var tx types.Transaction
			if err := tx.UnmarshalBinary(raw); err != nil {
				return nil, eth.InputError{Code: eth.InvalidPayloadAttributes, Inner: fmt.Errorf("decode transaction %d: %w", i, err)}
			}
			if _, err := types.Sender(c.signer, &tx); err != nil {
				return nil, eth.InputError{Code: eth.InvalidPayloadAttributes, Inner: fmt.Errorf("recover sender of transaction %d: %w", i, err)}
			}
		}
	}
	b := &payloadBuild{
		client:      c.EngineClient,
		state:       *state,
		attrs:       *attrs,
		forcedEmpty: attrs.NoTxPool,
		nextNonce:   make(map[common.Address]uint64),
	}
	b.attrs.NoTxPool = true
	b.attrs.Transactions = slices.Clone(attrs.Transactions)
	fc, err := c.EngineClient.ForkchoiceUpdate(ctx, state, &b.attrs)
	if err != nil || fc.PayloadStatus.Status != eth.ExecutionValid || fc.PayloadID == nil {
		return fc, err
	}
	b.info = eth.PayloadInfo{ID: *fc.PayloadID, Timestamp: uint64(attrs.Timestamp)}
	// A derived batch requires every transaction. Resolve the build
	// now so a skipped user transaction reaches the action's invalid-
	// attributes path, while RPC failures keep their original error.
	if derived {
		if _, err := b.execute(ctx); err != nil {
			return nil, err
		}
	}
	c.engine.build = b
	return fc, nil
}

func (c *ActionClient) GetPayload(ctx context.Context, info eth.PayloadInfo) (*eth.ExecutionPayloadEnvelope, error) {
	b := c.engine.build
	if b == nil || b.info != info {
		return c.EngineClient.GetPayload(ctx, info)
	}
	payload, err := b.execute(ctx)
	if err == nil {
		c.engine.build = nil
	}
	return payload, err
}

func (b *payloadBuild) execute(ctx context.Context) (*eth.ExecutionPayloadEnvelope, error) {
	if b.payload != nil {
		return b.payload, nil
	}
	info := b.info
	if len(b.nextNonce) > 0 {
		fc, err := b.client.ForkchoiceUpdate(ctx, &b.state, &b.attrs)
		if err != nil {
			return nil, err
		}
		if fc.PayloadStatus.Status != eth.ExecutionValid || fc.PayloadID == nil {
			return nil, fmt.Errorf("rebuild on %s failed: %v", b.state.HeadBlockHash, fc.PayloadStatus)
		}
		info.ID = *fc.PayloadID
	}
	env, err := b.client.GetPayload(ctx, info)
	if err != nil {
		return nil, err
	}
	if env.ExecutionPayload == nil || env.ExecutionPayload.ParentHash != b.state.HeadBlockHash {
		return nil, fmt.Errorf("Reth returned an unexpected parent for payload %s", info.ID)
	}
	got, want := env.ExecutionPayload.Transactions, b.attrs.Transactions
	if !slices.EqualFunc(got, want, func(a, b eth.Data) bool { return bytes.Equal(a, b) }) {
		err := fmt.Errorf("unexpected transactions in Reth payload %s: got %d, want %d", info.ID, len(got), len(want))
		if b.forcedEmpty && len(b.nextNonce) == 0 && missingUserTx(want, got) {
			return nil, eth.InputError{Code: eth.InvalidPayloadAttributes, Inner: err}
		}
		return nil, err
	}
	b.payload = env
	return env, nil
}

// Only a subsequence with every deposit intact can represent skipped
// user transactions. Keep any other payload mismatch as a test failure.
func missingUserTx(want, got []eth.Data) bool {
	if len(got) >= len(want) {
		return false
	}
	for _, tx := range want {
		if len(got) > 0 && bytes.Equal(got[0], tx) {
			got = got[1:]
		} else if optypes.IsDepositTxBytes(tx) {
			return false
		}
	}
	return len(got) == 0
}

func (e *L2Engine) RemainingBlockGas(t Testing) uint64 {
	t.Helper()
	if e.build == nil {
		return 0
	}
	env, err := e.build.execute(t.Ctx())
	require.NoError(t, err)
	p := env.ExecutionPayload
	require.LessOrEqual(t, p.GasUsed, p.GasLimit)
	return uint64(p.GasLimit - p.GasUsed)
}

func (e *L2Engine) ForcedEmpty() bool { return e.build != nil && e.build.forcedEmpty }

func (e *L2Engine) ActL2IncludeTxIgnoreForcedEmpty(from common.Address) Action {
	return func(t Testing) { e.includeNextTx(t, from) }
}

func (e *L2Engine) ActL2IncludeTx(from common.Address) Action {
	return func(t Testing) {
		if e.ForcedEmpty() {
			return
		}
		e.includeNextTx(t, from)
	}
}

// Select only the exact sender nonce on the build parent. Pool pruning
// after a reorg is asynchronous and map iteration order is unspecified.
func (e *L2Engine) includeNextTx(t Testing, from common.Address) {
	t.Helper()
	b := e.build
	if b == nil {
		t.InvalidAction("no L2 build in progress")
		return
	}
	nonce, ok := b.nextNonce[from]
	if !ok {
		var err error
		nonce, err = e.ethCl.NonceAtHash(t.Ctx(), from, b.state.HeadBlockHash)
		require.NoError(t, err)
	}
	tx, err := retry.Do(t.Ctx(), 50, retry.Fixed(20*time.Millisecond), func() (*types.Transaction, error) {
		var pool struct{ Pending map[string]*types.Transaction }
		if err := e.ethCl.Client().CallContext(t.Ctx(), &pool, "txpool_contentFrom", from); err != nil {
			return nil, err
		}
		tx := pool.Pending[strconv.FormatUint(nonce, 10)]
		if tx == nil {
			return nil, fmt.Errorf("no pending transaction from %s with nonce %d", from, nonce)
		}
		return tx, nil
	})
	require.NoError(t, err)
	require.NoError(t, b.add(tx, from))
}

func (b *payloadBuild) add(tx *types.Transaction, from common.Address) error {
	data, err := tx.MarshalBinary()
	if err != nil {
		return err
	}
	b.attrs.Transactions = append(b.attrs.Transactions, data)
	b.nextNonce[from] = tx.Nonce() + 1
	b.payload = nil
	return nil
}

// IncludeTx bypasses the pool. Execution is deferred to getPayload so
// large batches are executed once, even when selected one tx at a time.
func (e *L2Engine) IncludeTx(tx *types.Transaction, from common.Address) error {
	if e.build == nil {
		return fmt.Errorf("no L2 build in progress")
	}
	if e.ForcedEmpty() {
		return fmt.Errorf("transaction in forced-empty block")
	}
	return e.build.add(tx, from)
}
