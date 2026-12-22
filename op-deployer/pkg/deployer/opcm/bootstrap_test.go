package opcm

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	opservice "github.com/ethereum-optimism/optimism/op-service"
)

// The Mantle bundle does not ship OP's superchain or dispute-game scripts.
// Set OP_INTEROP_ARTIFACTS to the compatible OP release's forge-artifacts directory.
func opGenesis(t *testing.T) (*Scripts, *forge.GenesisState) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires Forge and OP contract artifacts")
	}
	dir := os.Getenv("OP_INTEROP_ARTIFACTS")
	if dir == "" {
		root, err := opservice.FindMonorepoRoot(".")
		require.NoError(t, err)
		dir = filepath.Join(root, "packages", "contracts-bedrock", "forge-artifacts")
		if _, err := os.Stat(filepath.Join(dir, "DeploySuperchain.s.sol", "DeploySuperchain.json")); os.IsNotExist(err) {
			t.Skip("set OP_INTEROP_ARTIFACTS to the OP contracts forge-artifacts directory")
		}
	}
	artifacts := foundry.OpenArtifactsDir(dir)
	state := forge.NewGenesisState(common.Address{1}, 900, true)
	bundle, err := forge.NewGenesisBundle(t.Context(), artifacts.FS, state)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, bundle.Close()) })
	scripts, err := NewGenesisScripts(t.Context(), bundle, artifacts.FS, GameScripts{Alphabet: true, MIPS: true})
	require.NoError(t, err)
	return scripts, state
}
