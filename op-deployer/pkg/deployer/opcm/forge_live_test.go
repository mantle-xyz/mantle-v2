package opcm

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/broadcaster"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	opservice "github.com/ethereum-optimism/optimism/op-service"
	"github.com/ethereum-optimism/optimism/op-service/testutils/devnet"
)

func TestReplayBroadcast(t *testing.T) {
	from, to := common.Address{'F'}, common.Address{'T'}
	chainID := big.NewInt(31337)
	for _, tt := range []struct {
		name   string
		modify func(*forge.Transaction)
		want   broadcaster.BroadcastType
		err    string
	}{
		{name: "call", want: broadcaster.BroadcastCall},
		{name: "create", modify: func(tx *forge.Transaction) { tx.To = nil }, want: broadcaster.BroadcastCreate},
		{name: "foreign sender", modify: func(tx *forge.Transaction) { tx.From = to }, err: "does not match deployer"},
		{name: "nonce drift", modify: func(tx *forge.Transaction) { tx.Nonce++ }, err: "nonce mismatch"},
		{name: "wrong chain", modify: func(tx *forge.Transaction) { tx.ChainID = (*hexutil.Big)(big.NewInt(1)) }, err: "does not match L1"},
		{name: "missing chain", modify: func(tx *forge.Transaction) { tx.ChainID = nil }, err: "does not match L1"},
		{name: "access list", modify: func(tx *forge.Transaction) { tx.AccessList = types.AccessList{{Address: to}} }, err: "unsupported"},
		{name: "unsupported type", modify: func(tx *forge.Transaction) { tx.Type = types.AccessListTxType }, err: "unsupported"},
		{name: "missing value", modify: func(tx *forge.Transaction) { tx.Value = nil }, err: "invalid simulated transaction value"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tx := forge.Transaction{
				From: from, To: &to, Nonce: 3, Value: (*hexutil.U256)(uint256.NewInt(7)),
				Input: []byte{1, 2}, ChainID: (*hexutil.Big)(chainID), Type: types.DynamicFeeTxType,
			}
			if tt.modify != nil {
				tt.modify(&tx)
			}
			out, err := replayBroadcast(tx, chainID, from, 3)
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, out.Type)
			require.Equal(t, from, out.From)
			require.Equal(t, uint64(tx.Nonce), out.Nonce)
			require.Equal(t, []byte(tx.Input), []byte(out.Input))
			require.EqualValues(t, 7, (*uint256.Int)(out.Value).Uint64())
			if tx.To != nil {
				require.Equal(t, *tx.To, out.To)
			}
		})
	}
}

func TestRequireReplayNonce(t *testing.T) {
	from := common.Address{'F'}
	for _, tt := range []struct {
		name            string
		latest, pending uint64
		err             string
	}{
		{name: "settled", latest: 5, pending: 5},
		{name: "pending transaction", latest: 5, pending: 6, err: "nonce mismatch"},
		{name: "account moved on", latest: 6, pending: 6, err: "nonce mismatch"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     json.RawMessage   `json:"id"`
					Method string            `json:"method"`
					Params []json.RawMessage `json:"params"`
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				require.Equal(t, "eth_getTransactionCount", req.Method)
				nonce := tt.latest
				if string(req.Params[1]) == `"pending"` {
					nonce = tt.pending
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"%#x"}`, req.ID, nonce)
			}))
			defer server.Close()
			client, err := ethclient.Dial(server.URL)
			require.NoError(t, err)
			defer client.Close()
			err = requireReplayNonce(context.Background(), client, from, 5)
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestNonceGuardSigner(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	chainID := big.NewInt(31337)
	expected := uint64(3)
	var stopped error
	sign := nonceGuardSigner(key, chainID, &expected, func(err error) { stopped = err })
	tx := func(nonce uint64, tip int64) *types.Transaction {
		return types.NewTx(&types.DynamicFeeTx{ChainID: chainID, Nonce: nonce, GasTipCap: big.NewInt(tip), GasFeeCap: big.NewInt(100), Gas: 21_000})
	}

	_, err = sign(context.Background(), from, tx(3, 1))
	require.NoError(t, err)
	_, err = sign(context.Background(), from, tx(3, 2))
	require.NoError(t, err, "a fee bump signs again at the same nonce")
	require.NoError(t, stopped)
	_, err = sign(context.Background(), from, tx(4, 1))
	require.ErrorContains(t, err, "deployment nonce changed")
	require.Equal(t, stopped, err, "a refusal stops the send")
	expected++
	_, err = sign(context.Background(), from, tx(4, 1))
	require.NoError(t, err)
	_, err = sign(context.Background(), from, tx(3, 1))
	require.ErrorContains(t, err, "deployment nonce changed")
}

func TestReplayRejectsPartialBatch(t *testing.T) {
	from := common.Address{19: 1}
	id := big.NewInt(900)
	tx := forge.Transaction{From: from, ChainID: (*hexutil.Big)(id), Value: new(hexutil.U256)}
	// A valid first transaction must not be sent if the last nonce is a duplicate.
	txs, err := replayBroadcasts([]forge.Transaction{tx, tx}, id, from, 0, 2)
	require.ErrorContains(t, err, "nonce mismatch")
	require.Nil(t, txs)

	// Even a contiguous list cannot be replayed if Forge dropped the last transaction.
	for _, list := range [][]forge.Transaction{nil, {tx}, {tx, tx, tx}} {
		txs, err := replayBroadcasts(list, id, from, 0, 2)
		require.ErrorContains(t, err, "incomplete simulation")
		require.Nil(t, txs)
	}
	txs, err = replayBroadcasts(nil, id, from, 0, 0)
	require.NoError(t, err)
	require.Empty(t, txs)
}

func TestCheckScriptOutput(t *testing.T) {
	outputs := abi.Arguments{{Type: abi.Type{T: abi.AddressTy}}}
	raw, err := outputs.Pack(common.Address{19: 1})
	require.NoError(t, err)
	require.NoError(t, checkScriptOutput(outputs, raw))
	require.Error(t, checkScriptOutput(outputs, raw[:31]))
	require.ErrorContains(t, checkScriptOutput(outputs, append(raw, 0)), "non-canonical")
	require.NoError(t, checkScriptOutput(nil, nil))
	require.Error(t, checkScriptOutput(nil, raw))
}

func TestForgeLiveMantleProxies(t *testing.T) {
	if testing.Short() {
		t.Skip("requires anvil, forge and the Mantle contract artifacts")
	}
	root, err := opservice.FindMonorepoRoot(".")
	require.NoError(t, err)
	artifacts := foundry.OpenArtifactsDir(filepath.Join(root, "packages", "contracts-bedrock", "forge-artifacts"))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	logger := log.New()
	url, client := devnet.DefaultAnvilRPC(t, logger)
	defer client.Close()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	require.NoError(t, client.Client().CallContext(ctx, nil, "anvil_setBalance", from, "0x56bc75e2d63100000"))
	live, err := NewForgeLive(ctx, artifacts.FS, url, key, logger)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, live.Close()) })

	read, err := live.LiveScript(ctx, "DeployProxies", true)
	require.NoError(t, err)
	_, err = RunMantleDeployProxiesScript(read)
	require.ErrorContains(t, err, "read-only script")
	require.NoError(t, requireReplayNonce(ctx, client, from, 0))

	scripts, err := NewMantleLiveScripts(ctx, live)
	require.NoError(t, err)
	out, err := RunMantleDeployProxiesScript(scripts.DeployProxies)
	require.NoError(t, err)
	require.NoError(t, requireReplayNonce(ctx, client, from, 14))
	require.Equal(t, crypto.CreateAddress(from, 0), out.AddressManager)
	require.Equal(t, crypto.CreateAddress(from, 1), out.ProxyAdmin)
	for contract, owner := range map[common.Address]common.Address{out.AddressManager: out.ProxyAdmin, out.ProxyAdmin: from} {
		call := ethereum.CallMsg{To: &contract, Data: crypto.Keccak256([]byte("owner()"))[:4]}
		data, err := client.CallContract(ctx, call, nil)
		require.NoError(t, err)
		require.Equal(t, common.LeftPadBytes(owner.Bytes(), 32), data, contract)
	}
	for _, addr := range []common.Address{out.AddressManager, out.ProxyAdmin, out.SystemConfigProxy, out.OptimismPortalProxy, out.L1StandardBridgeProxy, out.L2OutputOracleProxy} {
		code, err := client.CodeAt(ctx, addr, nil)
		require.NoError(t, err)
		require.NotEmpty(t, code, addr)
	}
}

// The deployer nonce is zero, but Forge simulated a send at nonce five.
// Ensure the signer cancels txmgr retries and nothing reaches the chain.
func TestSendReplayStopsOnNonceRefusal(t *testing.T) {
	if testing.Short() {
		t.Skip("requires anvil")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	logger := log.New()
	_, client := devnet.DefaultAnvilRPC(t, logger)
	defer client.Close()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	require.NoError(t, client.Client().CallContext(ctx, nil, "anvil_setBalance", from, "0x56bc75e2d63100000"))
	chain, err := client.ChainID(ctx)
	require.NoError(t, err)
	txs := []broadcaster.Broadcast{{From: from, To: common.Address{'T'}, Type: broadcaster.BroadcastCall, Nonce: 5, Value: new(hexutil.U256)}}
	_, err = sendReplay(ctx, logger, client, key, chain, 5, txs)
	require.ErrorContains(t, err, "deployment nonce changed")
	require.NoError(t, requireReplayNonce(ctx, client, from, 0))
}
