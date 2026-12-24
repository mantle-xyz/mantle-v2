package genesis

import (
	"encoding/json"
	"math/big"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	opgenesis "github.com/ethereum-optimism/optimism/op-core/genesis"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	opservice "github.com/ethereum-optimism/optimism/op-service"
)

type genesisL1 struct{ header *types.Header }

func (l1 genesisL1) GetBlockByNumber(_ rpc.BlockNumber, _ bool) (*types.Header, error) {
	return l1.header, nil
}

func TestGenesisL2(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Forge and built contracts")
	}
	root, err := opservice.FindMonorepoRoot(".")
	require.NoError(t, err)
	project := filepath.Join(root, "packages", "contracts-bedrock")
	l1 := genesisL1{&types.Header{
		Number: big.NewInt(10), Time: 1700000000, Difficulty: big.NewInt(0),
		UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash,
	}}
	server := rpc.NewServer()
	defer server.Stop()
	require.NoError(t, server.RegisterName("eth", l1))
	httpServer := httptest.NewServer(server)
	defer httpServer.Close()

	dir := t.TempDir()
	genesisFile := filepath.Join(dir, "genesis.json")
	rollupFile := filepath.Join(dir, "rollup.json")
	app := &cli.App{Commands: Subcommands}
	err = app.RunContext(t.Context(), []string{"genesis", "l2",
		"--l1-rpc", httpServer.URL,
		"--deploy-config", filepath.Join(project, "deploy-config/mantle-devnet.json"),
		"--l1-deployments", filepath.Join(root, "op-chain-ops/genesis/testdata/l1-deployments.json"),
		"--outfile.l2", genesisFile, "--outfile.rollup", rollupFile,
	})
	require.NoError(t, err)
	var g opgenesis.Genesis
	var r rollup.Config
	for name, out := range map[string]any{genesisFile: &g, rollupFile: &r} {
		b, err := os.ReadFile(name)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, out))
	}
	require.NoError(t, r.Check())
	require.Equal(t, l1.header.Hash(), r.Genesis.L1.Hash)
	require.Equal(t, g.ToBlock().Hash(), r.Genesis.L2.Hash)
	require.Equal(t, g.Config.ChainID, r.L2ChainID)
	require.Equal(t, g.Config.MantleArsiaTime, r.MantleArsiaTime)
}

func TestGenesisL2InvalidForkSchedule(t *testing.T) {
	root, err := opservice.FindMonorepoRoot(".")
	require.NoError(t, err)
	for _, test := range []struct{ name, config, want string }{
		{"missing minimum fork", "{}", "ProxyOwnerUpgrade must be active at genesis"},
		{"missing predecessor", `{"l2GenesisMantleArsiaTimeOffset":"0x0"}`, "prior fork mantle_limb missing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.json")
			require.NoError(t, os.WriteFile(path, []byte(test.config), 0600))
			app := &cli.App{Commands: Subcommands}
			out := filepath.Join(dir, "genesis.json")
			err := app.RunContext(t.Context(), []string{"genesis", "l2",
				"--l1-rpc", "http://127.0.0.1:0", "--foundry-dir", dir,
				"--deploy-config", path,
				"--l1-deployments", filepath.Join(root, "op-chain-ops/genesis/testdata/l1-deployments.json"),
				"--outfile.l2", out,
			})
			require.ErrorContains(t, err, test.want)
			require.NoFileExists(t, out)
		})
	}
}

func TestGenesisL2MissingArtifacts(t *testing.T) {
	root, err := opservice.FindMonorepoRoot(".")
	require.NoError(t, err)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "foundry.toml"), nil, 0o600))
	app := &cli.App{Commands: Subcommands}
	out := filepath.Join(dir, "genesis.json")
	err = app.RunContext(t.Context(), []string{"genesis", "l2",
		"--l1-rpc", "http://127.0.0.1:0",
		"--foundry-dir", dir,
		"--deploy-config", filepath.Join(root, "packages/contracts-bedrock/deploy-config/mantle-devnet.json"),
		"--l1-deployments", filepath.Join(root, "op-chain-ops/genesis/testdata/l1-deployments.json"),
		"--outfile.l2", out,
	})
	require.ErrorContains(t, err, "missing L2Genesis artifact")
	require.NoFileExists(t, out)
	require.NoDirExists(t, filepath.Join(dir, ".testdata"))
}
