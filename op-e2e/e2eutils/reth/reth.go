// Package reth runs op-reth as an external subprocess and exposes it as a
// services.EthInstance, so op-e2e can use op-reth as the L2 execution layer.
// The launch/genesis/JWT/readiness machinery mirrors op-devstack/sysgo, which
// already drives op-reth this way.
package reth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/node"
	"github.com/ethereum/go-ethereum/rpc"

	opgenesis "github.com/ethereum-optimism/optimism/op-core/genesis"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/services"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/wait"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/endpoint"
	"github.com/ethereum-optimism/optimism/op-service/logpipe"
	oprpc "github.com/ethereum-optimism/optimism/op-service/rpc"
)

// Config carries the op-e2e-level EL knobs that translate onto the op-reth CLI.
type Config struct {
	// SequencerHTTP, when non-empty, wires op-reth to forward transactions to the
	// sequencer via --rollup.sequencer-http (sentry tx-forwarding).
	SequencerHTTP string
	// DataDir is the base directory for the op-reth data directory and logs.
	// Callers should pass t.TempDir() so the test framework owns cleanup even if
	// the test panics before Close.
	DataDir string
	// Action tests may exercise Limb fees with very large gas budgets.
	// Use the genesis block limit for pool admission and lift the RPC fee cap.
	ActionTxPool bool
}

// Instance is a running op-reth process exposed through services.EthInstance.
type Instance struct {
	close   func() error
	userRPC endpoint.RPC
	authRPC endpoint.RPC
}

var _ services.EthInstance = (*Instance)(nil)

func (i *Instance) UserRPC() endpoint.RPC { return i.userRPC }

func (i *Instance) AuthRPC() endpoint.RPC { return i.authRPC }

// Close stops the child before the test removes its data directory.
func (i *Instance) Close() error {
	return i.close()
}

// InitL2 starts a Mantle Reth node with an isolated genesis and ephemeral RPC ports.
func InitL2(ctx context.Context, lgr log.Logger, name string, genesis *opgenesis.Genesis, jwtPath string, cfg Config) (*Instance, error) {
	if cfg.DataDir == "" || genesis == nil {
		return nil, errors.New("op-reth requires a temporary directory and genesis")
	}
	bin := os.Getenv("OP_RETH_EXEC_PATH")
	if bin == "" {
		bin = "op-reth"
	}
	execPath, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("install Mantle op-reth or set OP_RETH_EXEC_PATH: %w", err)
	}
	dataDir := filepath.Join(cfg.DataDir, "data")
	logDir := filepath.Join(cfg.DataDir, "logs")
	chainConfigPath := filepath.Join(cfg.DataDir, "genesis.json")
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	genesisData, err := json.Marshal(genesis)
	if err != nil {
		return nil, fmt.Errorf("marshal genesis: %w", err)
	}
	if err := os.WriteFile(chainConfigPath, genesisData, 0o600); err != nil {
		return nil, fmt.Errorf("write genesis: %w", err)
	}
	args := []string{
		"node",
		"--addr=127.0.0.1",
		"--authrpc.addr=127.0.0.1",
		"--authrpc.jwtsecret=" + jwtPath,
		"--authrpc.port=0",
		"--builder.deadline=2",
		"--builder.interval=100ms",
		"--chain=" + chainConfigPath,
		"--color=never",
		"--datadir=" + dataDir,
		"--disable-discovery",
		"--http",
		"--http.api=admin,debug,eth,net,trace,txpool,web3,rpc,reth,miner",
		"--http.addr=127.0.0.1",
		"--http.port=0",
		"--ipcdisable",
		"--log.file.directory=" + logDir,
		"--log.stdout.format=json",
		"--port=0",
		"--nat=none",
		"--rpc.eth-proof-window=10000",
		"--with-unused-ports",
		"--ws",
		"--ws.api=admin,debug,eth,net,trace,txpool,web3,rpc,reth,miner",
		"--ws.addr=127.0.0.1",
		"--ws.port=0",
		"-vvvv",
	}
	if cfg.ActionTxPool {
		args = append(args, "--rpc.txfeecap=0", fmt.Sprintf("--txpool.gas-limit=%d", genesis.GasLimit))
	}
	if cfg.SequencerHTTP != "" {
		args = append(args, "--rollup.sequencer-http="+cfg.SequencerHTTP)
	}

	// Discover the listening ports from the structured logs after reth binds them.
	urls := make(chan [2]string, 3)
	writeLog := logpipe.ToLogger(lgr.New("name", name, "component", "op-reth"))
	stdout := logpipe.NewLineBuffer(func(line []byte) {
		entry := logpipe.ParseRustStructuredLogs(line)
		switch entry.LogMessage() {
		case "RPC HTTP server started", "RPC WS server started", "RPC auth server started":
			if url, ok := entry.FieldValue("url").(string); ok {
				select {
				case urls <- [2]string{entry.LogMessage(), url}:
				default:
				}
			}
		}
		writeLog(entry)
	})
	stderr := logpipe.NewLineBuffer(func(line []byte) {
		writeLog(logpipe.ParseRustStructuredLogs(line))
	})
	cmd := exec.Command(execPath, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start op-reth node: %w", err)
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	inst := &Instance{close: sync.OnceValue(func() error {
		select {
		case <-exited:
		default:
			_ = cmd.Process.Signal(os.Interrupt)
			select {
			case <-exited:
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				<-exited
			}
		}
		return errors.Join(stdout.Close(), stderr.Close())
	})}
	closeOnErr := func(cause error) (*Instance, error) {
		return nil, errors.Join(cause, inst.Close())
	}
	var userHTTPURL, userWSURL, authURL string
	for userHTTPURL == "" || userWSURL == "" || authURL == "" {
		select {
		case <-ctx.Done():
			return closeOnErr(fmt.Errorf("waiting for op-reth RPC: %w", ctx.Err()))
		case <-exited:
			if waitErr == nil {
				return closeOnErr(errors.New("op-reth exited before RPC startup"))
			}
			return closeOnErr(fmt.Errorf("op-reth exited before RPC startup: %w", waitErr))
		case event := <-urls:
			switch event[0] {
			case "RPC HTTP server started":
				userHTTPURL = event[1]
			case "RPC WS server started":
				userWSURL = event[1]
			case "RPC auth server started":
				authURL = event[1]
			}
		}
	}
	inst.userRPC = endpoint.WsOrHttpRPC{
		WsURL:   "ws://" + userWSURL,
		HttpURL: "http://" + userHTTPURL,
	}
	inst.authRPC = endpoint.WsOrHttpRPC{
		WsURL:   "ws://" + authURL,
		HttpURL: "http://" + authURL,
	}

	client, err := ethclient.DialContext(ctx, endpoint.SelectRPC(endpoint.PreferHttpRPC, inst.userRPC))
	if err != nil {
		return closeOnErr(fmt.Errorf("dial op-reth user RPC: %w", err))
	}
	defer client.Close()
	if err := wait.ForNodeUp(ctx, client, lgr); err != nil {
		return closeOnErr(fmt.Errorf("op-reth did not come up: %w", err))
	}

	lgr.Info("op-reth is ready", "name", name, "userHTTPRPC", userHTTPURL, "userWSRPC", userWSURL, "authRPC", authURL)
	return inst, nil
}

// Dial connects to both Engine and user RPC. The caller closes both clients.
func (i *Instance) Dial(ctx context.Context, lgr log.Logger, jwtPath string) (client.RPC, *ethclient.Client, error) {
	secret, err := oprpc.ObtainJWTSecret(lgr, jwtPath, false)
	if err != nil {
		return nil, nil, err
	}
	auth, err := client.NewRPC(ctx, lgr, endpoint.SelectRPC(endpoint.PreferHttpRPC, i.AuthRPC()), client.WithGethRPCOptions(rpc.WithHTTPAuth(node.NewJWTAuth(secret))))
	if err != nil {
		return nil, nil, err
	}
	user, err := ethclient.DialContext(ctx, endpoint.SelectRPC(endpoint.PreferHttpRPC, i.UserRPC()))
	if err != nil {
		auth.Close()
		return nil, nil, err
	}
	return auth, user, nil
}
