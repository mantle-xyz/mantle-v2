package forge

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
)

//go:embed BundleL1.s.sol
var l1Wrapper []byte

// GenesisState is the state of a genesis deployment. Each script runs offline in its own forge
// process: it loads this state, and the state it leaves replaces it.
type GenesisState struct {
	// Allocs holds the accounts, the sender included.
	Allocs *foundry.ForgeAllocs
	// Sender sends the transactions of the scripts.
	Sender common.Address
	// ChainID is the chain ID that the scripts see. Some code has it built in, such as the Permit2
	// preinstall.
	ChainID uint64
	// NoCodeSizeLimit admits contracts over the EIP-170 limit, such as the lite profile's, and lets
	// the scripts run a build of such a profile.
	NoCodeSizeLimit bool
}

// NewGenesisState returns an empty state for a genesis deployment on the chain with the given ID.
// forge puts its own CREATE2 deployer in the state.
func NewGenesisState(sender common.Address, chainID uint64, noCodeSizeLimit bool) *GenesisState {
	return &GenesisState{
		Allocs:          &foundry.ForgeAllocs{Accounts: types.GenesisAlloc{}},
		Sender:          sender,
		ChainID:         chainID,
		NoCodeSizeLimit: noCodeSizeLimit,
	}
}

// SetBalance sets the balance of an account.
func (g *GenesisState) SetBalance(addr common.Address, balance *big.Int) {
	acc := g.account(addr)
	acc.Balance = new(big.Int).Set(balance)
	g.Allocs.Accounts[addr] = acc
}

// Wipe removes the code, nonce and balance of an account.
func (g *GenesisState) Wipe(addr common.Address) {
	acc := g.account(addr)
	acc.Code = nil
	acc.Nonce = 0
	acc.Balance = new(big.Int)
	g.Allocs.Accounts[addr] = acc
	g.normalize()
}

func (g *GenesisState) account(addr common.Address) types.Account {
	acc, ok := g.Allocs.Accounts[addr]
	if !ok {
		return types.Account{Balance: new(big.Int)}
	}
	return acc
}

// GenesisBundle runs a sequence of scripts from a source-free contract release.
// Like OP #23666, each invocation gets the previous allocation and sender.
// No signing material or RPC connection is needed.
type GenesisBundle struct {
	dir   string
	State *GenesisState
}

func NewGenesisBundle(ctx context.Context, artifacts foundry.StatDirFs, state *GenesisState) (*GenesisBundle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if artifacts == nil || state == nil || state.Allocs == nil {
		return nil, fmt.Errorf("missing L1 genesis artifacts or state")
	}
	dir, err := PrepareBundle(ctx, artifacts, "BundleL1.s.sol", l1Wrapper)
	if err != nil {
		return nil, err
	}
	return &GenesisBundle{dir: dir, State: state}, nil
}

func (b *GenesisBundle) Close() error { return os.RemoveAll(b.dir) }

func (b *GenesisBundle) Run(ctx context.Context, name string, data []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g := b.State
	scratch := filepath.Join(b.dir, ".testdata")
	if err := os.MkdirAll(scratch, 0700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(scratch, "stage-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	stateIn := filepath.Join(dir, "in.json")
	stateOut := filepath.Join(dir, "out.json")
	senderOut := filepath.Join(dir, "sender.bin")
	// Forge starts an offline sender at nonce 1. Always restore the real nonce,
	// including zero for the very first CREATE.
	in := g.Allocs.Copy()
	in.Accounts[g.Sender] = g.account(g.Sender)
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(stateIn, raw, 0600); err != nil {
		return nil, err
	}
	client := NewClient(PathBinary())
	client.Wd = b.dir
	client.Env = append(ScriptEnv(),
		"OP_DEPLOYER_STATE_IN="+stateIn,
		"OP_DEPLOYER_STATE_OUT="+stateOut,
		"OP_DEPLOYER_SENDER_OUT="+senderOut,
		"OP_DEPLOYER_ARTIFACT=forge-artifacts/"+name+".s.sol/"+name+".json",
		"FOUNDRY_ISOLATE=false",
	)
	var stdout, stderr bytes.Buffer
	client.Stdout, client.Stderr = &stdout, &stderr
	opts := []string{"--offline", "--quiet", "--sender", g.Sender.Hex(), "--chain-id", strconv.FormatUint(g.ChainID, 10), "--block-number", "0", "--block-timestamp", "0"}
	if g.NoCodeSizeLimit {
		opts = append(opts, "--disable-code-size-limit")
	}
	if _, err := client.RunScript(ctx, "scripts/BundleL1.s.sol:BundleL1", "runWithBytes(bytes)", data, opts...); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("run L1 script %s: %w\n%s%s", name, err, stdout.String(), stderr.String())
	}
	allocs, err := foundry.LoadForgeAllocs(stateOut)
	if err != nil {
		return nil, fmt.Errorf("read %s allocations: %w", name, err)
	}
	result, err := os.ReadFile(senderOut)
	if err != nil {
		return nil, fmt.Errorf("read %s sender: %w", name, err)
	}
	// BundleL1 writes a uint64 nonce, a uint256 balance, and raw return data.
	const prefix = 8 + 32
	if len(result) < prefix {
		return nil, fmt.Errorf("missing sender state for %s", name)
	}
	allocs.Accounts[g.Sender] = types.Account{Nonce: binary.BigEndian.Uint64(result[:8]), Balance: new(big.Int).SetBytes(result[8:prefix])}
	g.Allocs = allocs
	g.normalize()
	return result[prefix:], nil
}

// normalize drops zero storage slots and empty accounts, as the EVM does.
func (g *GenesisState) normalize() {
	for addr, acc := range g.Allocs.Accounts {
		for slot, value := range acc.Storage {
			if value == (common.Hash{}) {
				delete(acc.Storage, slot)
			}
		}
		if len(acc.Code) == 0 {
			acc.Code = nil
		}
		if len(acc.Storage) == 0 {
			acc.Storage = nil
		}
		if acc.Nonce == 0 && acc.Balance.Sign() == 0 && acc.Code == nil && acc.Storage == nil {
			delete(g.Allocs.Accounts, addr)
			continue
		}
		g.Allocs.Accounts[addr] = acc
	}
}
