package opcm

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/broadcaster"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	opcrypto "github.com/ethereum-optimism/optimism/op-service/crypto"
	"github.com/ethereum-optimism/optimism/op-service/retry"
)

// l1WaitTimeout bounds each wait for the L1 RPC: for the deployer's pending transactions to be
// mined, and for the head to reach the block of the last send. A transaction that another program
// sends with the deployer key, such as a funding transfer, is mined within a few blocks.
const l1WaitTimeout = 2 * time.Minute

// l1PollInterval is how often a wait reads the L1 RPC again.
const l1PollInterval = 2 * time.Second

// maxSimulations bounds the runs of a script whose deployer nonce moves between its simulation and
// its first send.
const maxSimulations = 3

// ForgeLive owns one L1 session. Only the Go broadcaster receives the key.
// Scripts run sequentially, each on a fork that includes the previous send.
type ForgeLive struct {
	Client    *ethclient.Client
	chainID   *big.Int
	key       *ecdsa.PrivateKey
	logger    log.Logger
	runner    *forge.Client
	rpcURL    string
	artifacts foundry.ArtifactsFS
	sentBlock uint64
}

func NewForgeLive(ctx context.Context, artifacts foundry.StatDirFs, url string, key *ecdsa.PrivateKey, logger log.Logger) (*ForgeLive, error) {
	if url == "" {
		return nil, errors.New("l1 RPC URL required for live deployment")
	}
	if key == nil {
		return nil, errors.New("private key required for live deployment")
	}
	client, err := ethclient.DialContext(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("dial L1: %w", err)
	}
	chainID, err := client.ChainID(ctx)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("read L1 chain ID: %w", err)
	}
	if !chainID.IsUint64() || chainID.Sign() == 0 {
		client.Close()
		return nil, fmt.Errorf("unsupported L1 chain ID %s", chainID)
	}
	runner, err := forge.NewProjectClient(ctx, artifacts)
	if err != nil {
		client.Close()
		return nil, err
	}
	if logger == nil {
		logger = log.Root()
	}
	return &ForgeLive{Client: client, chainID: chainID, key: key, logger: logger, runner: runner, rpcURL: url, artifacts: foundry.ArtifactsFS{FS: artifacts}}, nil
}

// ChainID is the chain bound to the signer when this session was created.
func (l *ForgeLive) ChainID() uint64 { return l.chainID.Uint64() }

func (l *ForgeLive) Close() error {
	l.Client.Close()
	return nil
}

// LiveScript binds a release artifact's typed run method to a keyless
// simulation. View scripts may never authorize a transaction.
func (l *ForgeLive) LiveScript(ctx context.Context, name string, readOnly bool) (forge.ForgeScript, error) {
	return l.liveScript(ctx, name, readOnly, 0)
}

func (l *ForgeLive) liveScript(ctx context.Context, name string, readOnly bool, requiredTxs int) (forge.ForgeScript, error) {
	return loadBundleScript(l.artifacts, name, func(contract abi.ABI, data []byte) ([]byte, error) {
		m, err := contract.MethodById(data)
		if err != nil {
			return nil, err
		}
		return l.run(ctx, name, data[4:], m.Outputs, readOnly, requiredTxs)
	})
}

func (l *ForgeLive) run(ctx context.Context, name string, data []byte, outputs abi.Arguments, readOnly bool, requiredTxs int) ([]byte, error) {
	from := crypto.PubkeyToAddress(l.key.PublicKey)
	for run := 1; ; run++ {
		head, nonce, err := waitForSettledNonce(ctx, l.logger, l.Client, from, l.sentBlock)
		if err != nil {
			return nil, err
		}
		out, transactions, err := l.runner.RunDeployment(ctx, name, data, "--no-storage-caching",
			"--sender", from.Hex(), "--rpc-url", l.rpcURL, "--fork-block-number", head.Number.String(), "--skip-simulation")
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("simulate %s: %s", name, strings.ReplaceAll(err.Error(), l.rpcURL, "[L1 RPC]"))
		}
		if err := checkScriptOutput(outputs, out); err != nil {
			return nil, fmt.Errorf("invalid %s result: %w", name, err)
		}
		if readOnly && len(transactions) > 0 {
			return nil, fmt.Errorf("read-only script %s attempted to send %d transactions", name, len(transactions))
		}
		bcasts, err := replayBroadcasts(transactions, l.chainID, from, nonce, requiredTxs)
		if err != nil {
			return nil, fmt.Errorf("check %s transactions: %w", name, err)
		}
		if len(bcasts) == 0 {
			return out, nil
		}
		// Never simulate again after the first send. The signer guards each
		// subsequent nonce, including replacement transactions.
		if err := requireReplayNonce(ctx, l.Client, from, nonce); err != nil {
			if run == maxSimulations {
				return nil, fmt.Errorf("deployer nonce check failed after %d simulations: %w", run, err)
			}
			l.logger.Warn("deployer nonce changed, simulating again", "err", err)
			continue
		}
		sentBlock, err := sendReplay(ctx, l.logger, l.Client, l.key, l.chainID, nonce, bcasts)
		l.sentBlock = max(l.sentBlock, sentBlock)
		if err != nil {
			return nil, err
		}
		return out, nil
	}
}

// ABI decoding in the typed script caller happens after Call returns.
// Reject an incomplete or non-canonical result before signing anything.
func checkScriptOutput(outputs abi.Arguments, raw []byte) error {
	values, err := outputs.Unpack(raw)
	if err != nil {
		return err
	}
	canonical, err := outputs.Pack(values...)
	if err != nil {
		return err
	}
	if !bytes.Equal(canonical, raw) {
		return errors.New("non-canonical script output")
	}
	return nil
}

// waitForSettledNonce waits until the L1 head includes the block of the last send and the deployer
// has no pending transaction, and returns the head and the deployer's nonce at it.
func waitForSettledNonce(ctx context.Context, logger log.Logger, client *ethclient.Client, from common.Address, sentBlock uint64) (*types.Header, uint64, error) {
	return retry.Do2(ctx, l1WaitAttempts(), retry.Fixed(l1PollInterval), func() (*types.Header, uint64, error) {
		head, err := l1Head(ctx, client, sentBlock)
		if err != nil {
			logger.Info("waiting for the L1 head", "err", err)
			return nil, 0, err
		}
		nonce, err := client.NonceAt(ctx, from, head.Number)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to read deployer nonce: %w", err)
		}
		if err := requireReplayNonce(ctx, client, from, nonce); err != nil {
			logger.Info("waiting for the deployer's pending transactions", "err", err)
			return nil, 0, err
		}
		return head, nonce, nil
	})
}

func l1WaitAttempts() int {
	return max(1, int(l1WaitTimeout/l1PollInterval))
}

// l1Head returns the L1 head, or an error when it is behind sentBlock: a backend of a load-balanced
// RPC can lag the one that served the receipt of the last send.
func l1Head(ctx context.Context, client *ethclient.Client, sentBlock uint64) (*types.Header, error) {
	head, err := client.HeaderByNumber(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to read L1 head: %w", err)
	}
	if head.Number == nil || !head.Number.IsUint64() {
		return nil, fmt.Errorf("invalid L1 head number %v", head.Number)
	}
	if number := head.Number.Uint64(); number < sentBlock {
		return nil, fmt.Errorf("L1 head %d is behind block %d of the last deployment transaction", number, sentBlock)
	}
	return head, nil
}

// sendReplay sends bcasts with txmgr, one at a time from nonce on, and returns the block of the last
// receipt.
func sendReplay(ctx context.Context, logger log.Logger, client *ethclient.Client, key *ecdsa.PrivateKey, chainID *big.Int, nonce uint64, bcasts []broadcaster.Broadcast) (uint64, error) {
	// The signer stops the send when it refuses a nonce: txmgr would retry the signing for a minute.
	sendCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	expectedNonce := nonce
	live, err := broadcaster.NewKeyedBroadcaster(broadcaster.KeyedBroadcasterOpts{
		Logger:  logger,
		ChainID: chainID,
		Client:  client,
		Signer:  nonceGuardSigner(key, chainID, &expectedNonce, stop),
		From:    crypto.PubkeyToAddress(key.PublicKey),
	})
	if err != nil {
		return 0, fmt.Errorf("failed to create live broadcaster: %w", err)
	}
	var sentBlock uint64
	for i, tx := range bcasts {
		logger.Info("sending forge transaction", "index", i+1, "total", len(bcasts), "nonce", expectedNonce)
		live.Hook(tx)
		results, err := live.Broadcast(sendCtx)
		if err != nil {
			if cause := context.Cause(sendCtx); cause != nil && ctx.Err() == nil {
				err = cause
			}
			return sentBlock, fmt.Errorf("failed to broadcast deployment transaction at nonce %d: %w", expectedNonce, err)
		}
		if len(results) != 1 || results[0].Receipt == nil || results[0].Receipt.BlockNumber == nil {
			return sentBlock, fmt.Errorf("missing deployment receipt at nonce %d", expectedNonce)
		}
		if !results[0].Receipt.BlockNumber.IsUint64() {
			return sentBlock, fmt.Errorf("invalid receipt block number at nonce %d", expectedNonce)
		}
		sentBlock = results[0].Receipt.BlockNumber.Uint64()
		expectedNonce++
	}
	return sentBlock, nil
}

// nonceGuardSigner signs only a transaction at *expected, the nonce that forge simulated, and calls
// stop with its error when it refuses one. txmgr signs again at the same nonce to bump a fee, which
// the guard allows.
func nonceGuardSigner(key *ecdsa.PrivateKey, chainID *big.Int, expected *uint64, stop context.CancelCauseFunc) opcrypto.SignerFn {
	sign := opcrypto.PrivateKeySignerFn(key, chainID)
	return func(_ context.Context, address common.Address, tx *types.Transaction) (*types.Transaction, error) {
		if tx.Nonce() != *expected {
			err := fmt.Errorf("deployment nonce changed: expected %d, got %d", *expected, tx.Nonce())
			stop(err)
			return nil, err
		}
		return sign(address, tx)
	}
}

// requireReplayNonce checks that the deployer's latest and pending nonces are both expected: that it
// has no pending transaction and no other activity.
func requireReplayNonce(ctx context.Context, client *ethclient.Client, from common.Address, expected uint64) error {
	latest, err := client.NonceAt(ctx, from, nil)
	if err != nil {
		return fmt.Errorf("failed to read deployer nonce: %w", err)
	}
	pending, err := client.PendingNonceAt(ctx, from)
	if err != nil {
		return fmt.Errorf("failed to read pending deployer nonce: %w", err)
	}
	if latest != expected || pending != expected {
		return fmt.Errorf("deployer %s nonce mismatch: expected latest and pending %d, got latest %d and pending %d; resolve pending transactions or concurrent account activity, or use an RPC endpoint whose backends agree, before retrying", from, expected, latest, pending)
	}
	return nil
}

// replayBroadcasts checks the transactions that forge recorded and returns them as broadcasts, from
// nonce on.
func replayBroadcasts(transactions []forge.Transaction, chainID *big.Int, from common.Address, nonce uint64, requiredTxs int) ([]broadcaster.Broadcast, error) {
	// Nonce continuity alone cannot detect a missing suffix, including an empty list.
	if requiredTxs > 0 && len(transactions) != requiredTxs {
		return nil, fmt.Errorf("incomplete simulation: got %d transactions, expected %d", len(transactions), requiredTxs)
	}
	bcasts := make([]broadcaster.Broadcast, 0, len(transactions))
	for i, tx := range transactions {
		bcast, err := replayBroadcast(tx, chainID, from, nonce+uint64(i))
		if err != nil {
			return nil, err
		}
		bcasts = append(bcasts, bcast)
	}
	return bcasts, nil
}

func replayBroadcast(tx forge.Transaction, chainID *big.Int, from common.Address, nonce uint64) (broadcaster.Broadcast, error) {
	if tx.From != from {
		return broadcaster.Broadcast{}, fmt.Errorf("simulated transaction sender %s does not match deployer %s", tx.From, from)
	}
	if uint64(tx.Nonce) != nonce {
		return broadcaster.Broadcast{}, fmt.Errorf("simulated transaction nonce mismatch: expected %d, got %d", nonce, tx.Nonce)
	}
	if (tx.Type != types.LegacyTxType && tx.Type != types.DynamicFeeTxType) || len(tx.AccessList) != 0 {
		return broadcaster.Broadcast{}, fmt.Errorf("unsupported simulated transaction type or access list: %d", tx.Type)
	}
	if tx.ChainID == nil || (*big.Int)(tx.ChainID).Cmp(chainID) != 0 {
		return broadcaster.Broadcast{}, fmt.Errorf("simulated transaction chain ID does not match L1 %s", chainID)
	}
	if tx.Value == nil {
		return broadcaster.Broadcast{}, errors.New("invalid simulated transaction value")
	}
	out := broadcaster.Broadcast{
		From:  tx.From,
		Input: tx.Input,
		Value: tx.Value,
		Type:  broadcaster.BroadcastCall,
		Nonce: uint64(tx.Nonce),
	}
	if tx.To == nil {
		out.Type = broadcaster.BroadcastCreate
	} else {
		out.To = *tx.To
	}
	return out, nil
}

// NewLiveDeployScript checks the release ABI before running a deployment.
// Read-only lookups use the same simulation but refuse any broadcast.
func NewLiveDeployScript[I, O any](ctx context.Context, live *ForgeLive, name string, readOnly bool) (forge.DeployScriptWithOutput[I, O], error) {
	return loadDeployment[I, O](live.scriptLoader(ctx), name, readOnly)
}
