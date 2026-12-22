package pipeline

import (
	"crypto/sha256"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-chain-ops/genesis"
	"github.com/ethereum-optimism/optimism/op-core/forks"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/l2genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
	opservice "github.com/ethereum-optimism/optimism/op-service"
)

// Compare both Forge paths to the legacy script host at 8b318bd00.
func TestMantleL2GenesisForge(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Forge and built contracts")
	}
	root, err := opservice.FindMonorepoRoot(".")
	require.NoError(t, err)
	contracts := filepath.Join(root, "packages", "contracts-bedrock")
	deployments, err := genesis.NewL1Deployments(filepath.Join(root, "op-chain-ops/genesis/testdata/l1-deployments.json"))
	require.NoError(t, err)
	deployer := common.Address{1}
	for fork, want := range map[forks.MantleForkName]string{
		forks.MantleLimb:    "ba58a70884d6d3a628b6d0680ce3b803a93e737e8d4f0e423c5b2659c8a32c10",
		forks.MantleArsia:   "27eb6cbc96954b9befbf7f7d38c263ebbf9c28e84fddfcb77c6d7aa21305316d",
		forks.MantleElysium: "58cbb6f93ca4144494621d168e0fb733f963e8c76c6ca6e8787f150c019b15bb",
	} {
		t.Run(string(fork), func(t *testing.T) {
			cfg, err := genesis.NewDeployConfig(filepath.Join(contracts, "deploy-config/mantle-devnet.json"))
			require.NoError(t, err)
			cfg.SetDeployments(deployments)
			cfg.ActivateMantleForkAtOffset(fork, 0)
			cfg.FundDevAccounts = fork != forks.MantleElysium
			cfg.GasPriceOracleTokenRatio = 3141
			input := l2genesis.FromConfig(cfg)
			got, err := l2genesis.Generate(t.Context(), contracts, deployer, input)
			require.NoError(t, err)

			artifacts := foundry.OpenArtifactsDir(filepath.Join(contracts, "forge-artifacts"))
			bundled, err := l2genesis.GenerateFromArtifacts(t.Context(), artifacts.FS, deployer, input)
			require.NoError(t, err)
			require.Equal(t, got.Accounts, bundled.Accounts)
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			require.Equal(t, common.HexToHash(want), common.Hash(sha256.Sum256(raw)))
		})
	}
}

func TestMantleL2GenesisResume(t *testing.T) {
	id := common.Hash{1}
	intent := &state.Intent{Chains: []*state.ChainIntent{{ID: id}}}
	chain := &state.ChainState{ID: id}
	st := &state.State{Chains: []*state.ChainState{chain}}
	pEnv := &Env{Logger: log.New()}
	err := GenerateMantleL2Genesis(t.Context(), pEnv, intent, ArtifactsBundle{}, st, id)
	require.ErrorContains(t, err, "missing L2 contract artifacts")
	require.Nil(t, chain.Allocs)
	existing := &state.GzipData[foundry.ForgeAllocs]{Data: &foundry.ForgeAllocs{}}
	chain.Allocs = existing
	require.NoError(t, GenerateMantleL2Genesis(t.Context(), pEnv, intent, ArtifactsBundle{}, st, id))
	require.Same(t, existing, chain.Allocs)
}
