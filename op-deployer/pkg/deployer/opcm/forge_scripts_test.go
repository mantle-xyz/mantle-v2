package opcm

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	opservice "github.com/ethereum-optimism/optimism/op-service"
)

func TestGameRegistrationRejectsIncompatibleABI(t *testing.T) {
	for _, signature := range []string{
		`[{"type":"function","name":"run","inputs":[{"type":"address"}]}]`,
		`[{"type":"function","name":"run","inputs":[{"type":"bytes"}]}]`,
		`[{"type":"function","name":"run","inputs":[{"type":"tuple","components":[{"type":"address","name":"impl"},{"type":"address","name":"factory"},{"type":"address","name":"anchorStateRegistry"},{"type":"uint32","name":"gameType"},{"type":"bytes","name":"gameArgs"}]}]}]`,
	} {
		contract, err := abi.JSON(strings.NewReader(signature))
		require.NoError(t, err)
		_, err = bindGameRegistration(&bundleScript{contract: contract})
		require.Error(t, err)
	}
}

func TestGameRegistration(t *testing.T) {
	contract, err := abi.JSON(strings.NewReader(`[{"type":"function","name":"run","inputs":[{"type":"address"}]},{"type":"function","name":"run","inputs":[{"type":"tuple","components":[{"type":"address","name":"factory"},{"type":"address","name":"impl"},{"type":"address","name":"anchorStateRegistry"},{"type":"uint32","name":"gameType"},{"type":"bytes","name":"gameArgs"}]}]}]`))
	require.NoError(t, err)
	input := SetDisputeGameImplInput{Factory: common.Address{1}, Impl: common.Address{2}, AnchorStateRegistry: common.Address{3}, GameType: 42, GameArgs: []byte{1, 2, 3}, UseV2: true}
	var got []byte
	register, err := bindGameRegistration(&bundleScript{contract: contract, call: func(_ abi.ABI, data []byte) ([]byte, error) { got = data; return nil, nil }})
	require.NoError(t, err)
	require.NoError(t, register(input))
	expected, err := contract.Pack("run0", gameRegistration{input.Factory, input.Impl, input.AnchorStateRegistry, input.GameType, input.GameArgs})
	require.NoError(t, err)
	require.Equal(t, expected, got)
}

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
