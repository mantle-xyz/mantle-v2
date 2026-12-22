package opcm

import (
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	opservice "github.com/ethereum-optimism/optimism/op-service"
	"github.com/ethereum-optimism/optimism/op-service/testutils/devnet"
)

func TestGameRegistrationRejectsIncompatibleABI(t *testing.T) {
	for _, signature := range []string{
		`[{"type":"function","name":"run","inputs":[{"type":"bytes"}]}]`,
		`[{"type":"function","name":"run","inputs":[{"type":"tuple","components":[{"type":"address","name":"impl"},{"type":"address","name":"factory"},{"type":"address","name":"anchorStateRegistry"},{"type":"uint32","name":"gameType"},{"type":"bytes","name":"gameArgs"}]}]}]`,
	} {
		contract, err := abi.JSON(strings.NewReader(signature))
		require.NoError(t, err)
		_, err = bindGameRegistration(&bundleScript{contract: contract})
		require.Error(t, err)
	}
}

// The two release ABIs must pass identical arguments. Exercise both through
// the real Forge wrappers, including a transitional overloaded release.
func TestGameRegistration(t *testing.T) {
	if testing.Short() {
		t.Skip("requires forge and anvil")
	}
	ctx := t.Context()
	url, src := devnet.DefaultAnvilRPC(t, log.New())
	defer src.Close()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	sender := crypto.PubkeyToAddress(key.PublicKey)
	require.NoError(t, src.Client().CallContext(ctx, nil, "anvil_setBalance", sender, "0x56bc75e2d63100000"))
	input := SetDisputeGameImplInput{
		Factory: common.BigToAddress(big.NewInt(101)), Impl: common.BigToAddress(big.NewInt(102)),
		AnchorStateRegistry: common.BigToAddress(big.NewInt(103)), GameType: 42, GameArgs: []byte{1, 2, 3}, UseV2: true,
	}
	for _, tc := range []struct{ name, methods string }{
		{"legacy", legacyRegistration},
		{"typed", typedRegistration},
		{"overloaded", "function run(address) external pure { revert(); }" + typedRegistration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "src"), 0700))
			source := registrationFixture + tc.methods + "}"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "SetDisputeGameImpl.s.sol"), []byte(source), 0600))
			build := forge.NewClient(forge.PathBinary())
			build.Wd, build.Env = dir, forge.ScriptEnv()
			require.NoError(t, build.Build(ctx, "--offline"))
			artifacts := foundry.OpenArtifactsDir(filepath.Join(dir, "out"))
			genesis := forge.NewGenesisState(sender, 900, true)
			bundle, err := forge.NewGenesisBundle(ctx, artifacts.FS, genesis)
			require.NoError(t, err)
			defer bundle.Close()
			register, err := genesisScriptLoader(ctx, bundle, artifacts.FS)("SetDisputeGameImpl", false)
			require.NoError(t, err)
			run, err := bindGameRegistration(register)
			require.NoError(t, err)
			require.NoError(t, run(input))
			require.EqualValues(t, 1, genesis.Allocs.Accounts[sender].Nonce)
			require.NotEmpty(t, genesis.Allocs.Accounts[crypto.CreateAddress(sender, 0)].Code)

			nonce, err := src.NonceAt(ctx, sender, nil)
			require.NoError(t, err)
			live, err := NewForgeLive(ctx, artifacts.FS, url, key, log.New())
			require.NoError(t, err)
			defer live.Close()
			register, err = live.LiveScript(ctx, "SetDisputeGameImpl", false)
			require.NoError(t, err)
			run, err = bindGameRegistration(register)
			require.NoError(t, err)
			require.NoError(t, run(input))
			require.NoError(t, requireReplayNonce(ctx, src, sender, nonce+1))
			code, err := src.CodeAt(ctx, crypto.CreateAddress(sender, nonce), nil)
			require.NoError(t, err)
			require.Equal(t, genesis.Allocs.Accounts[crypto.CreateAddress(sender, 0)].Code, code)
		})
	}
}

const registrationFixture = `// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;
interface Vm { function broadcast(address sender) external; }
interface Legacy {
    function factory() external view returns (address);
    function impl() external view returns (address);
    function anchorStateRegistry() external view returns (address);
    function gameType() external view returns (uint32);
    function gameArgs() external view returns (bytes memory);
}
contract Marker {}
contract SetDisputeGameImpl {
    struct Input {
        address factory;
        address impl;
        address anchorStateRegistry;
        uint32 gameType;
        bytes gameArgs;
    }
    function check(Input memory input) internal {
        require(input.factory == address(101) && input.impl == address(102));
        require(input.anchorStateRegistry == address(103) && input.gameType == 42);
        require(keccak256(input.gameArgs) == keccak256(hex"010203"));
        Vm(address(uint160(uint256(keccak256("hevm cheat code"))))).broadcast(msg.sender);
        new Marker();
    }
`
const typedRegistration = `function run(Input memory input) external { check(input); }`
const legacyRegistration = `function run(Legacy input) external {
    check(Input(input.factory(), input.impl(), input.anchorStateRegistry(), input.gameType(), input.gameArgs()));
}`

// Compare OP's setPreinstalls entry point independently of Mantle's
// setMantlePreinstalls. Both are shipped in the same release artifact.
func TestGenesisPreinstalls(t *testing.T) {
	if testing.Short() {
		t.Skip("requires forge and the compiled contracts")
	}
	root, err := opservice.FindMonorepoRoot(".")
	require.NoError(t, err)
	artifacts := foundry.OpenArtifactsDir(filepath.Join(root, "packages", "contracts-bedrock", "forge-artifacts"))
	sender := common.Address{1}
	genesis := forge.NewGenesisState(sender, 1337, true)
	bundle, err := forge.NewGenesisBundle(t.Context(), artifacts.FS, genesis)
	require.NoError(t, err)
	defer bundle.Close()
	run, err := genesisScriptLoader(t.Context(), bundle, artifacts.FS).preinstalls("setPreinstalls")
	require.NoError(t, err)
	require.NoError(t, run())
	genesis.Wipe(sender)
	require.NotEmpty(t, genesis.Allocs.Accounts)
	require.NotContains(t, genesis.Allocs.Accounts, sender)
	current, err := json.Marshal(genesis.Allocs)
	require.NoError(t, err)
	// Legacy setPreinstalls output on chain 1337 at 8b318bd00.
	require.Equal(t, common.HexToHash("0xecd998215aa8e20d235bbe657d3d123132241a97e3d48cddfde11dd432aba4d4"), crypto.Keccak256Hash(current))

	// A custom intent must use its own L1 chain ID, not the host default.
	other := forge.NewGenesisState(sender, 900, true)
	otherBundle, err := forge.NewGenesisBundle(t.Context(), artifacts.FS, other)
	require.NoError(t, err)
	defer otherBundle.Close()
	otherRun, err := genesisScriptLoader(t.Context(), otherBundle, artifacts.FS).preinstalls("setPreinstalls")
	require.NoError(t, err)
	require.NoError(t, otherRun())
	other.Wipe(sender)
	permit2 := common.HexToAddress("0x000000000022D473030F116dDEE9F6B43aC78BA3")
	require.NotEqual(t, crypto.Keccak256Hash(genesis.Allocs.Accounts[permit2].Code), crypto.Keccak256Hash(other.Allocs.Accounts[permit2].Code))
	delete(other.Allocs.Accounts, permit2)
	delete(genesis.Allocs.Accounts, permit2)
	require.Equal(t, genesis.Allocs, other.Allocs)
}
