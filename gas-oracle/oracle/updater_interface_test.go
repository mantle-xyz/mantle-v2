package oracle

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"github.com/ethereum-optimism/optimism/gas-oracle/bindings"
	"github.com/ethereum-optimism/optimism/gas-oracle/flags"
)

func TestIsDifferenceSignificant(t *testing.T) {
	tests := []struct {
		name   string
		a      uint64
		b      uint64
		sig    float64
		expect bool
	}{
		{name: "test 1", a: 1, b: 1, sig: 0.05, expect: false},
		{name: "test 2", a: 4, b: 1, sig: 0.25, expect: true},
		{name: "test 3", a: 3, b: 1, sig: 0.1, expect: true},
		{name: "test 4", a: 4, b: 1, sig: 0.9, expect: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := isDifferenceSignificant(tc.a, tc.b, tc.sig)
			if result != tc.expect {
				t.Fatalf("mismatch %s", tc.name)
			}
		})
	}
}

type oracleRPC struct {
	operator      common.Address
	failNextRead  sync.Map
	stalledMethod atomic.Value
	sent          chan *types.Transaction
}

func (b *oracleRPC) ChainId() hexutil.Uint64 { return 5000 }

func (b *oracleRPC) waitIfStalled(ctx context.Context, method string) error {
	if b.stalledMethod.Load() == method {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
			return fmt.Errorf("%s did not receive cancellation", method)
		}
	}
	return nil
}

func (b *oracleRPC) Call(ctx context.Context, args struct{ Input hexutil.Bytes }, block string) (hexutil.Bytes, error) {
	abi, err := bindings.GasPriceOracleMetaData.GetAbi()
	if err != nil || len(args.Input) < 4 {
		return nil, errors.New("invalid contract call")
	}
	method, err := abi.MethodById(args.Input[:4])
	if err != nil {
		return nil, err
	}
	if _, fail := b.failNextRead.LoadAndDelete(method.Name); fail {
		return nil, fmt.Errorf("temporary %s failure", method.Name)
	}
	switch method.Name {
	case "operator":
		return method.Outputs.Pack(b.operator)
	case "tokenRatio":
		if err := b.waitIfStalled(ctx, "tokenRatio"); err != nil {
			return nil, err
		}
		return method.Outputs.Pack(big.NewInt(16000))
	case "scalar", "gasPrice", "l1BaseFee":
	default:
		return nil, fmt.Errorf("unexpected call %s", method.Name)
	}
	return method.Outputs.Pack(big.NewInt(1))
}

func (b *oracleRPC) GetCode(common.Address, string) hexutil.Bytes              { return hexutil.Bytes{1} }
func (b *oracleRPC) EstimateGas(map[string]any) hexutil.Uint64                 { return 100000 }
func (b *oracleRPC) GetTransactionCount(common.Address, string) hexutil.Uint64 { return 0 }
func (b *oracleRPC) GasPrice(ctx context.Context) (hexutil.Uint64, error) {
	return 1, b.waitIfStalled(ctx, "eth_gasPrice")
}
func (b *oracleRPC) SendRawTransaction(ctx context.Context, data hexutil.Bytes) (common.Hash, error) {
	if err := b.waitIfStalled(ctx, "eth_sendRawTransaction"); err != nil {
		return common.Hash{}, err
	}
	var tx types.Transaction
	if err := tx.UnmarshalBinary(data); err != nil {
		return common.Hash{}, err
	}
	b.sent <- &tx
	return tx.Hash(), nil
}

func newTestConfig(t *testing.T) (*Config, *oracleRPC, *atomic.Bool) {
	t.Helper()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	backend := &oracleRPC{operator: crypto.PubkeyToAddress(key.PublicKey), sent: make(chan *types.Transaction, 4)}
	server := rpc.NewServer()
	require.NoError(t, server.RegisterName("eth", backend))
	node := httptest.NewServer(server)
	t.Cleanup(node.Close)
	t.Cleanup(server.Stop)

	var healthy atomic.Bool
	prices := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !healthy.Load() {
			http.Error(w, "price unavailable", http.StatusServiceUnavailable)
			return
		}
		price := "9000"
		if r.URL.Query().Get("symbol") == "MNTUSDT" {
			price = "1"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"retCode":0,"result":{"list":[{"indexPrice":%q}]}}`, price)
	}))
	t.Cleanup(prices.Close)

	config := &Config{
		EthereumHttpUrl: node.URL, LayerTwoHttpUrl: node.URL, TokenRatioCexURL: prices.URL, TokenRatioDexURL: prices.URL,
		TokenRatioUpdateFrequencySecond: 1, TokenRatioEpochLengthSeconds: 1, TokenRatioSignificanceFactor: 0.001,
		TokenRatioScalar: 2, PrivateKey: key,
	}
	return config, backend, &healthy
}

func TestRestartAndUpdateAfterRPCFailure(t *testing.T) {
	config, backend, healthy := newTestConfig(t)
	for _, method := range []string{"gasPrice", "operator", "tokenRatio"} {
		backend.failNextRead.Store(method, true)
	}
	g, err := NewGasPriceOracle(config)
	require.NoError(t, err)
	defer g.Stop()
	quote, ready := g.tokenRatio.LatestQuote()
	require.Equal(t, 8000.0, quote)
	require.False(t, ready)
	update := func(ctx context.Context) error { return g.updateTokenRatio(ctx, g.makeOpts(ctx)) }
	backend.failNextRead.Store("scalar", true)
	require.ErrorContains(t, update(t.Context()), "temporary scalar failure")
	backend.stalledMethod.Store("tokenRatio")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, update(ctx), context.DeadlineExceeded)
	backend.stalledMethod.Store("")
	require.NoError(t, update(t.Context()))
	require.Empty(t, backend.sent)

	require.NoError(t, g.Start())
	time.Sleep(1200 * time.Millisecond) // both tickers have run with unavailable prices
	require.Empty(t, backend.sent)
	healthy.Store(true)
	select {
	case tx := <-backend.sent:
		require.Equal(t, big.NewInt(5000), tx.ChainId())
		// Two independent tickers: the sender can observe either the first
		// valid quote or a later one, but never the cold default.
		ratio := new(big.Int).SetBytes(tx.Data()[4:]).Uint64()
		require.Contains(t, []uint64{16800, 17640, 18000}, ratio)
	case <-time.After(6 * time.Second):
		t.Fatal("no signed update after RPC and price recovery")
	}
}

func TestUpdateTransactionRPCDeadlines(t *testing.T) {
	config, backend, healthy := newTestConfig(t)
	healthy.Store(true)
	g, err := NewGasPriceOracle(config)
	require.NoError(t, err)
	defer g.Stop()
	require.Eventually(t, func() bool {
		_, ready := g.tokenRatio.LatestQuote()
		return ready
	}, 5*time.Second, 20*time.Millisecond)

	for _, tc := range []struct{ method, wantError string }{
		{"eth_gasPrice", "suggest gas price"},
		{"eth_sendRawTransaction", "broadcast setTokenRatio"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			backend.stalledMethod.Store(tc.method)
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			err := g.updateTokenRatio(ctx, g.makeOpts(ctx))
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorContains(t, err, tc.wantError)
		})
	}
	backend.stalledMethod.Store("")
	require.NoError(t, g.updateTokenRatio(t.Context(), g.makeOpts(t.Context())))
	require.Len(t, backend.sent, 1)
}

type receiptBackend struct {
	DeployContractBackend
	poll func(context.Context) (*types.Receipt, error)
}

func (b receiptBackend) TransactionReceipt(ctx context.Context, _ common.Hash) (*types.Receipt, error) {
	return b.poll(ctx)
}

func TestReceiptDeadline(t *testing.T) {
	for _, stall := range []bool{false, true} {
		t.Run(fmt.Sprintf("stall=%v", stall), func(t *testing.T) {
			polls := 0
			b := receiptBackend{poll: func(ctx context.Context) (*types.Receipt, error) {
				polls++
				if stall {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, ethereum.NotFound
			}}
			ctx, cancel := context.WithTimeout(t.Context(), 750*time.Millisecond)
			defer cancel()
			_, err := waitForReceipt(ctx, b, types.NewTx(&types.LegacyTx{}))
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Positive(t, polls)
		})
	}
}

func TestWaitForReceiptConfig(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	for _, tc := range []struct {
		name, env, flag string
		want            bool
	}{
		{"default", "", "", false}, {"env false", "false", "", false}, {"env true", "true", "", true},
		{"flag false", "", "--wait-for-receipt=false", false}, {"flag true", "", "--wait-for-receipt", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("GAS_PRICE_ORACLE_WAIT_FOR_RECEIPT", tc.env)
			}
			app := cli.NewApp()
			waitFlag := *flags.WaitForReceiptFlag
			app.Flags = []cli.Flag{&waitFlag, &cli.StringFlag{Name: flags.PrivateKeyFlag.Name}}
			app.Action = func(ctx *cli.Context) error {
				require.Equal(t, tc.want, NewConfig(ctx).WaitForReceipt)
				return nil
			}
			args := []string{"gas-oracle", "--private-key=" + hexutil.Encode(crypto.FromECDSA(key))}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			require.NoError(t, app.Run(args))
		})
	}
}
