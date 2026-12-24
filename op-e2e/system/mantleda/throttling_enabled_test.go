package mantleda

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/ethereum-optimism/optimism/op-batcher/batcher"
	op_e2e "github.com/ethereum-optimism/optimism/op-e2e"
	"github.com/ethereum-optimism/optimism/op-e2e/system/e2esys"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
)

// TestThrottlingEnabled checks that Reth accepts the active DA limit.
func TestThrottlingEnabled(t *testing.T) {
	op_e2e.InitParallel(t)
	cfg, rc, seq, _, batcher, logs := setupTestWithEnabledThrottling(t)
	receipt := sendAndWaitForReceipt(t, cfg.Secrets.Alice, 0, bigTxSize, cfg.L2ChainIDBig(), seq)
	require.NoError(t, batcher.StartBatchSubmitting())
	require.Eventually(t, func() bool {
		return logs.FindLog(testlog.NewMessageFilter("Successfully set max DA size on endpoint"), testlog.NewAttributesFilter("max_tx_size", "100")) != nil
	}, 30*time.Second, 200*time.Millisecond)
	waitForSafeBlock(t, receipt.BlockNumber, rc)
}

// TestThrottlingEnabledFailure uses an RPC endpoint without the miner namespace.
// The regular Mantle Reth endpoint supports miner_setMaxDASize.
func TestThrottlingEnabledFailure(t *testing.T) {
	op_e2e.InitParallel(t)
	cfg, _, seq, _, batcher, logs := setupTestWithEnabledThrottling(t)
	server := rpc.NewServer()
	defer server.Stop()
	endpoint := httptest.NewServer(server)
	defer endpoint.Close()
	batcher.Config.ThrottleParams.Endpoints = []string{endpoint.URL}
	sendAndWaitForReceipt(t, cfg.Secrets.Alice, 0, bigTxSize, cfg.L2ChainIDBig(), seq)
	require.NoError(t, batcher.StartBatchSubmitting())
	require.Eventually(t, func() bool {
		return logs.FindLog(testlog.NewMessageContainsFilter("SetMaxDASize RPC method unavailable on endpoint")) != nil
	}, 30*time.Second, 200*time.Millisecond)
	logs.RequireMessageContained(t, "Starting DA throttling loop")
	logs.RequireMessageContained(t, "Setting max DA size on endpoint")
}

// setupTestWithEnabledThrottling sets up a test environment with throttling enabled.
func setupTestWithEnabledThrottling(t *testing.T) (e2esys.SystemConfig, *sources.RollupClient, *ethclient.Client, *ethclient.Client, *batcher.TestBatchSubmitter, *testlog.CapturingHandler) {
	// Create a capturing logger for the batcher to verify log messages
	// Use LevelDebug to capture all throttling-related logs including "Setting max DA size on endpoint"
	batcherLog, logHandler := testlog.CaptureLogger(t, log.LevelDebug)

	// Use Mantle Arsia configuration
	arsiaTimeOffset := hexutil.Uint64(0)
	cfg := e2esys.MantleArsiaSystemConfigP2PGossip(t, &arsiaTimeOffset)

	// Replace the default batcher logger with our capturing logger
	cfg.Loggers["batcher"] = batcherLog.New("role", "batcher")

	// Disable automatic batcher
	cfg.DisableBatcher = true

	// Set LowerThreshold = 1 to enable throttling
	// maxTxSize = 100 means only very small transactions are allowed
	sys, err := cfg.StartMantle(t,
		e2esys.WithBatcherThrottling(500*time.Millisecond, 1, 100, 0))
	require.NoError(t, err, "failed to start system")

	rollupClient := sys.RollupClient("verifier")
	l2Seq := sys.NodeClient("sequencer")
	l2Verif := sys.NodeClient("verifier")

	batcher := sys.BatchSubmitter.ThrottlingTestDriver()

	// Verify throttling configuration
	require.Equal(t, uint64(1), batcher.Config.ThrottleParams.LowerThreshold,
		"LowerThreshold should be 1")
	require.Equal(t, uint64(100), batcher.Config.ThrottleParams.TxSizeLowerLimit,
		"TxSizeLowerLimit should be 100")
	t.Log("Throttling enabled: LowerThreshold = 1, TxSizeLowerLimit = 100")

	return cfg, rollupClient, l2Seq, l2Verif, batcher, logHandler
}
