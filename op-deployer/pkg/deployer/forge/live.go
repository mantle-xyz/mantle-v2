package forge

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
)

//go:embed BundleLive.s.sol
var liveWrapper []byte

// LiveBundle stages a release once. Each simulation has a private broadcast
// directory, so one script can never pick up another script's transactions.
type LiveBundle struct {
	dir    string
	rpcURL string
}

func NewLiveBundle(ctx context.Context, artifacts foundry.StatDirFs, rpcURL string) (*LiveBundle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if artifacts == nil || rpcURL == "" {
		return nil, errors.New("missing L1 artifacts or RPC URL")
	}
	dir, err := PrepareBundle(ctx, artifacts, "BundleLive.s.sol", liveWrapper)
	if err != nil {
		return nil, err
	}
	return &LiveBundle{dir: dir, rpcURL: rpcURL}, nil
}

func (b *LiveBundle) Close() error { return os.RemoveAll(b.dir) }

// Simulate runs a keyless forge script at a fixed L1 block. The caller must
// check the entire transaction list against the L1 before signing any of it.
func (b *LiveBundle) Simulate(ctx context.Context, name string, data []byte, sender common.Address, chainID, block, nonce uint64) ([]byte, []Transaction, error) {
	scratch, err := os.MkdirTemp(b.dir, "run-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(scratch)
	broadcast := filepath.Join(scratch, "broadcast")
	client := NewClient(PathBinary())
	client.Wd = b.dir
	client.Env = append(ScriptEnv(), "FOUNDRY_BROADCAST="+broadcast,
		"OP_DEPLOYER_ARTIFACT=forge-artifacts/"+name+".s.sol/"+name+".json")
	var stderr bytes.Buffer
	client.Stdout, client.Stderr = io.Discard, &stderr
	stdout, err := client.RunScript(ctx, "scripts/BundleLive.s.sol:BundleLive", "runWithBytes(bytes)", data,
		"--offline", "--json", "--no-storage-caching", "--sender", sender.Hex(), "--rpc-url", b.rpcURL,
		"--fork-block-number", strconv.FormatUint(block, 10), "--skip-simulation")
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, fmt.Errorf("simulate %s at block %d: %w: %.512s", name, block, err, strings.ReplaceAll(stderr.String(), b.rpcURL, "[L1 RPC]"))
	}
	return readSimulation([]byte(stdout), broadcast, chainID, nonce)
}

func readSimulation(stdout []byte, broadcast string, chainID, nonce uint64) ([]byte, []Transaction, error) {
	// Forge prints a result line followed by progress and manifest paths.
	var result struct {
		Success  bool           `json:"success"`
		Returned *hexutil.Bytes `json:"returned"`
	}
	line, _, _ := bytes.Cut(bytes.TrimSpace(stdout), []byte("\n"))
	if err := json.Unmarshal(line, &result); err != nil {
		return nil, nil, fmt.Errorf("invalid forge script result: %w", err)
	}
	if !result.Success || result.Returned == nil {
		return nil, nil, errors.New("forge simulation did not report success and return data")
	}
	integer := abi.Type{T: abi.UintTy, Size: 64}
	outputs := abi.Arguments{{Type: integer}, {Type: integer}, {Type: abi.Type{T: abi.BytesTy}}}
	args, err := outputs.Unpack(*result.Returned)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid BundleLive output: %w", err)
	}
	first, end := args[0].(uint64), args[1].(uint64)
	if first != nonce || end < first {
		return nil, nil, fmt.Errorf("invalid simulated nonce range [%d,%d), expected start %d", first, end, nonce)
	}
	txs, err := readTransactions(broadcast, chainID, end-first)
	if err != nil {
		return nil, nil, err
	}
	return args[2].([]byte), txs, nil
}
