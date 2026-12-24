package fetch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"
)

// Reject unpinned reads, including storage lookups through the messenger proxy.
type mantleRPC struct {
	state  *fakeL1
	header *types.Header
}

func (m mantleRPC) GetBlockByNumber(_ rpc.BlockNumber, _ bool) *types.Header {
	return m.header
}

func (m mantleRPC) Call(ctx context.Context, msg struct {
	To    common.Address
	Input hexutil.Bytes
}, block rpc.BlockNumberOrHash) (hexutil.Bytes, error) {
	if block.BlockHash == nil || *block.BlockHash != m.header.Hash() {
		return nil, errors.New("eth_call not pinned to L1 header")
	}
	result, err := m.state.Call(ctx, msg.To, msg.Input)
	if errors.Is(err, errExecutionReverted) {
		return nil, &rpcCodeError{code: 3, msg: "execution reverted"}
	}
	return result, err
}

func (m mantleRPC) GetStorageAt(ctx context.Context, addr common.Address, slot common.Hash, block rpc.BlockNumberOrHash) (common.Hash, error) {
	if block.BlockHash == nil || *block.BlockHash != m.header.Hash() {
		return common.Hash{}, errors.New("eth_getStorageAt not pinned to L1 header")
	}
	return m.state.StorageAt(ctx, addr, slot)
}

func TestMantleFetchCLI(t *testing.T) {
	state := mantleContracts()
	server := rpc.NewServer()
	defer server.Stop()
	require.NoError(t, server.RegisterName("eth", mantleRPC{state, &types.Header{Number: big.NewInt(12), Difficulty: big.NewInt(0)}}))
	endpoint := httptest.NewServer(server)
	defer endpoint.Close()

	want, err := json.MarshalIndent(fetch(t, state).Config(), "", "  ")
	require.NoError(t, err)
	require.NotContains(t, string(want), "faultProofs")
	args := []string{"op-fetcher", "fetch", "--l1-rpc-url", endpoint.URL, "--system-config", systemConfig.Hex(), "--l1-standard-bridge", l1StandardBridge.Hex()}
	run := func(args []string) string {
		var stdout, stderr bytes.Buffer
		app := &cli.App{
			Writer: &stdout, ErrWriter: &stderr, Flags: GlobalFlags,
			Commands: []*cli.Command{{Name: "fetch", Flags: FetchChainInfoFlags, Action: FetchChainInfoCLI()}},
		}
		require.NoError(t, app.Run(args))
		return stdout.String()
	}
	require.Equal(t, string(want)+"\n", run(args))
	file := filepath.Join(t.TempDir(), "config.json")
	require.Empty(t, run(append(args, "--output-file", file)))
	got, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, want, got)
}
