package deployer

import (
	"bytes"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/addresses"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/integration_test/shared"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/opcm"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/pipeline"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
	"github.com/ethereum-optimism/optimism/op-service/testutils/devnet"
)

func TestRequiredGameScripts(t *testing.T) {
	intent := &state.Intent{Chains: []*state.ChainIntent{{}, {}}}
	games, err := requiredGameScripts(intent)
	require.NoError(t, err)
	require.Zero(t, games)
	intent.Chains[0].AdditionalDisputeGames = []state.AdditionalDisputeGame{{VMType: state.VMTypeAlphabet}}
	intent.Chains[1].AdditionalDisputeGames = []state.AdditionalDisputeGame{{VMType: state.VMTypeCannonNext}}
	games, err = requiredGameScripts(intent)
	require.NoError(t, err)
	require.Equal(t, opcm.GameScripts{Alphabet: true, MIPS: true}, games)
	intent.Chains[1].AdditionalDisputeGames[0].VMType = "invalid"
	_, err = requiredGameScripts(intent)
	require.ErrorContains(t, err, "unsupported VM")
}

func TestInitPreservesExistingDeployment(t *testing.T) {
	for _, existing := range [][]string{{"intent.toml"}, {"state.json"}, {"intent.toml", "state.json"}} {
		t.Run(strings.Join(existing, "+"), func(t *testing.T) {
			dir := t.TempDir()
			cfg := InitConfig{IntentType: state.IntentTypeCustom, L1ChainID: 900, L2ChainIDs: []common.Hash{common.HexToHash("0x385")}, Outdir: dir}
			for _, name := range existing {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("original "+name), 0600))
			}
			require.ErrorContains(t, Init(cfg), "refusing to overwrite")
			files, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Len(t, files, len(existing))
			for _, name := range existing {
				data, err := os.ReadFile(filepath.Join(dir, name))
				require.NoError(t, err)
				require.Equal(t, "original "+name, string(data))
			}
		})
	}
}

func TestApplyRejectsUnknownTargets(t *testing.T) {
	for _, target := range []DeploymentTarget{"calldata", "noop", "unknown", ""} {
		t.Run(string(target), func(t *testing.T) {
			cfg := ApplyConfig{DeploymentTarget: target}
			require.ErrorContains(t, cfg.Check(), "invalid deployment target")
			// Reject invalid targets before accessing the intent, artifacts or L1.
			opts := ApplyPipelineOpts{DeploymentTarget: target}
			require.ErrorContains(t, ApplyPipeline(t.Context(), opts), "invalid deployment target")
			require.ErrorContains(t, MantleApplyPipeline(t.Context(), opts), "invalid deployment target")
		})
	}
}

func TestMantleGenesisDeployerPrefund(t *testing.T) {
	sender := common.Address{1}
	intent := new(state.Intent)
	st := &state.State{Version: 1, Create2Salt: common.Hash{1}}
	require.NoError(t, checkGenesisInputs(intent, st, sender))
	intent.L1DevGenesisParams = &state.L1DevGenesisParams{Prefund: map[common.Address]*hexutil.U256{common.Address{2}: new(hexutil.U256)}}
	require.NoError(t, checkGenesisInputs(intent, st, sender))
	intent.L1DevGenesisParams.Prefund[sender] = new(hexutil.U256)
	require.ErrorContains(t, checkGenesisInputs(intent, st, sender), sender.Hex())
}

func TestGenesisRejectsPartialDeployment(t *testing.T) {
	_, _, keys := shared.DefaultPrivkey(t)
	missing := artifacts.MustNewFileLocator(filepath.Join(t.TempDir(), "missing"))
	intent, _ := shared.NewIntent(t, big.NewInt(900), keys, uint256.NewInt(901), missing, missing, 30_000_000)
	for _, st := range []*state.State{
		{Version: 1, Chains: []*state.ChainState{{ID: intent.Chains[0].ID}}},
		{Version: 1, SuperchainDeployment: &addresses.SuperchainContracts{}},
		{Version: 1, ImplementationsDeployment: &addresses.ImplementationsContracts{}},
	} {
		opts := ApplyPipelineOpts{DeploymentTarget: DeploymentTargetGenesis, Intent: intent, State: st}
		require.ErrorContains(t, MantleApplyPipeline(t.Context(), opts), "genesis requires fresh deployment state")
		require.ErrorContains(t, ApplyPipeline(t.Context(), opts), "genesis requires fresh deployment state")
		require.Zero(t, st.Create2Salt)
	}
}

func TestMantleGenesisRejectsSavedDeployment(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Forge and built contracts")
	}
	_, _, keys := shared.DefaultPrivkey(t)
	intent, st := shared.NewIntent(t, big.NewInt(900), keys, uint256.NewInt(901), artifacts.EmbeddedLocator, artifacts.EmbeddedLocator, 30_000_000)
	intent.L1DevGenesisParams = &state.L1DevGenesisParams{BlockParams: state.L1DevGenesisBlockParams{Timestamp: 1_700_000_000}}
	chain := intent.Chains[0]
	chain.L1MNT = common.HexToAddress("0x8000000000000000000000000000000000000000")
	chain.GasPriceOracleOwner = chain.Roles.SystemConfigOwner
	chain.GasPriceOracleTokenRatio = 4000
	dir := t.TempDir()
	opts := ApplyPipelineOpts{
		DeploymentTarget: DeploymentTargetGenesis,
		Intent:           intent,
		State:            st,
		Logger:           log.New(),
		StateWriter:      pipeline.WorkdirStateWriter(dir),
		CacheDir:         t.TempDir(),
	}
	require.NoError(t, MantleApplyPipeline(t.Context(), opts))
	hash := st.L1DevGenesis.ToBlock().Hash()
	portal := st.Chains[0].OptimismPortalProxy
	code := st.L1DevGenesis.Alloc[portal].Code
	require.NotEmpty(t, code)

	path := filepath.Join(dir, "state.json")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	opts.State, err = pipeline.ReadState(dir)
	require.NoError(t, err)
	require.ErrorContains(t, MantleApplyPipeline(t.Context(), opts), "genesis requires fresh deployment state")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after), "saved state.json changed")
	require.Equal(t, code, opts.State.L1StateDump.Data.Accounts[portal].Code)
	genesis := *st.L1DevGenesis
	genesis.Alloc = opts.State.L1StateDump.Data.Accounts
	require.Equal(t, hash, genesis.ToBlock().Hash())
	require.Equal(t, hash, opts.State.Chains[0].StartBlock.Hash)
}

// A bad L2 release, even for the last chain, must fail before the first L1 send.
func TestMantleLivePreflight(t *testing.T) {
	if testing.Short() {
		t.Skip("requires anvil, forge and the Mantle contract artifacts")
	}
	ctx := t.Context()
	url, client := devnet.DefaultAnvilRPC(t, log.New())
	defer client.Close()
	id, err := client.ChainID(ctx)
	require.NoError(t, err)
	_, key, keys := shared.DefaultPrivkey(t)
	from := crypto.PubkeyToAddress(key.PublicKey)
	start, err := client.PendingNonceAt(ctx, from)
	require.NoError(t, err)

	for _, test := range []struct{ name, want string }{
		{"legacy", "requires runWithBytes(bytes)"},
		{"wrong ABI", "incompatible L2Genesis field"},
		{"missing cache", "solidity-files-cache.json"},
		{"stale cache", "forge would compile"},
		{"oversized second chain", "invalid L2 chain ID"},
		{"out of order second chain", "prior fork mantle_limb has higher offset"},
		{"no supported genesis fork", "ProxyOwnerUpgrade must be active at genesis"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fs, err := artifacts.ExtractEmbedded(t.TempDir())
			require.NoError(t, err)
			root := filepath.Dir(fmt.Sprint(fs))
			path := filepath.Join(root, "forge-artifacts", "L2Genesis.s.sol", "L2Genesis.json")
			intent, st := shared.NewIntent(t, id, keys, uint256.NewInt(901), artifacts.EmbeddedLocator, artifacts.MustNewFileLocator(root), 30_000_000)
			switch test.name {
			case "legacy", "wrong ABI":
				raw, err := os.ReadFile(path)
				require.NoError(t, err)
				field := "runWithBytes"
				if test.name == "wrong ABI" {
					field = "l1ChainID"
				}
				require.True(t, bytes.Contains(raw, []byte(`"`+field+`"`)), "missing ABI name %s", field)
				raw = bytes.Replace(raw, []byte(`"`+field+`"`), []byte(`"unrecognized"`), 1)
				require.NoError(t, os.WriteFile(path, raw, 0600))
			case "missing cache":
				require.NoError(t, os.Remove(filepath.Join(root, "cache", "solidity-files-cache.json")))
			case "stale cache":
				src := filepath.Join(root, "scripts", "L2Genesis.s.sol")
				source, err := os.ReadFile(src)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(src, append(source, []byte("\n// Changed after build.\n")...), 0600))
			case "out of order second chain":
				second := shared.NewChainIntent(t, keys, id, uint256.NewInt(902), 30_000_000)
				second.DeployOverrides = map[string]any{"l2GenesisMantleLimbTimeOffset": "0x64", "l2GenesisMantleArsiaTimeOffset": "0x0"}
				intent.Chains = append(intent.Chains, second)
			case "no supported genesis fork":
				intent.GlobalDeployOverrides = map[string]any{
					"l2GenesisMantleProxyOwnerUpgradeTimeOffset": "0x64",
					"l2GenesisMantleEverestTimeOffset":           "0x64",
					"l2GenesisMantleEuboeaTimeOffset":            "0x64",
					"l2GenesisMantleSkadiTimeOffset":             "0x64",
					"l2GenesisMantleLimbTimeOffset":              "0x64",
					"l2GenesisMantleArsiaTimeOffset":             "0x64",
				}
			case "oversized second chain":
				intent.Chains = append(intent.Chains, shared.NewChainIntent(t, keys, id, new(uint256.Int).Lsh(uint256.NewInt(1), 64), 30_000_000))
			}
			dir := t.TempDir()
			err = MantleApplyPipeline(ctx, ApplyPipelineOpts{
				DeploymentTarget: DeploymentTargetLive, Intent: intent, State: st,
				DeployerPrivateKey: key, L1RPCUrl: url, Logger: log.New(),
				CacheDir: t.TempDir(), StateWriter: pipeline.WorkdirStateWriter(dir),
			})
			require.ErrorContains(t, err, "preflight L2 genesis")
			require.ErrorContains(t, err, test.want)
			require.NoFileExists(t, filepath.Join(dir, "state.json"))
			require.Empty(t, st.Chains)
			require.Nil(t, st.AppliedIntent)
			end, err := client.PendingNonceAt(ctx, from)
			require.NoError(t, err)
			require.Equal(t, start, end)
		})
	}
}
