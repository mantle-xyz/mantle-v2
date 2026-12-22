package pipeline

import (
	"crypto/sha256"
	"encoding/json"
	"math/big"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-chain-ops/genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/opcm"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
	opservice "github.com/ethereum-optimism/optimism/op-service"
)

// Use one L1 for two chains. Losing the sender nonce or any earlier script's
// state would change CREATE addresses or overwrite the first deployment.
func TestMantleL1GenesisForge(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Forge and built contracts")
	}
	root, err := opservice.FindMonorepoRoot(".")
	require.NoError(t, err)
	artifacts := foundry.OpenArtifactsDir(filepath.Join(root, "packages", "contracts-bedrock", "forge-artifacts"))
	sender := common.Address{1}
	faucet := common.Address{2}
	amount := (*hexutil.U256)(uint256.NewInt(314159))
	intent := &state.Intent{L1ChainID: 900, L1DevGenesisParams: &state.L1DevGenesisParams{Prefund: map[common.Address]*hexutil.U256{faucet: amount}}}
	intent.L1DevGenesisParams.BlockParams.Timestamp = 1_700_000_000
	for _, id := range []int64{901, 902} {
		intent.Chains = append(intent.Chains, &state.ChainIntent{ID: common.BigToHash(big.NewInt(id)), GasLimit: 30_000_000, MinBaseFee: 1,
			L1MNT: common.HexToAddress("0x8000000000000000000000000000000000000000"),
			Roles: state.ChainRoles{L1ProxyAdminOwner: sender, SystemConfigOwner: sender, UnsafeBlockSigner: common.Address{3}, Batcher: common.Address{4}, Proposer: common.Address{5}, Challenger: common.Address{6}},
		})
	}
	genesis := forge.NewGenesisState(sender, intent.L1ChainID, true)
	bundle, err := forge.NewGenesisBundle(t.Context(), artifacts.FS, genesis)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, bundle.Close()) })
	modern, err := opcm.NewMantleGenesisScripts(t.Context(), bundle, artifacts.FS)
	require.NoError(t, err)
	e := &Env{Logger: log.New(), Deployer: sender, Genesis: genesis, MantleScripts: modern}
	st := &state.State{Version: 1}
	for _, chain := range intent.Chains {
		require.NoError(t, DeployMantleProxies(e, intent, st, chain.ID))
		require.NoError(t, DeployMantleImplementations(e, intent, st, chain.ID))
		require.NoError(t, DeployMantleOPChain(e, intent, st, chain.ID))
	}
	require.NoError(t, PrefundL1DevGenesis(e, intent, st))
	require.NoError(t, PreinstallMantleL1DevGenesis(e, intent, st))
	require.NoError(t, SealL1DevGenesis(e, intent, st))
	for _, chain := range intent.Chains {
		require.NoError(t, SetStartBlockGenesisStrategy(e, intent, st, chain.ID))
	}
	require.NotEqual(t, st.Chains[0].OptimismPortalProxy, st.Chains[1].OptimismPortalProxy)
	// Legacy script host at 8b318bd00, using the same deterministic intent.
	require.Equal(t, common.HexToHash("0x653dde3a8ef2e02d805908683fd0a20d86265259ef04eea1bee7f51c10a7dd39"), st.L1DevGenesis.ToBlock().Hash())
	require.Equal(t, st.L1DevGenesis.ToBlock().Hash(), st.Chains[0].StartBlock.Hash)
	require.Equal(t, st.Chains[0].StartBlock, st.Chains[1].StartBlock)
	require.NotContains(t, st.L1DevGenesis.Alloc, sender)
	require.Equal(t, big.NewInt(314159), st.L1DevGenesis.Alloc[faucet].Balance)
	allocs, err := json.Marshal(st.L1StateDump.Data)
	require.NoError(t, err)
	require.Equal(t, common.HexToHash("7f7d0b2ce1d7996712b514b10f44c95c884b85c6211383bde9c56510397b5ec2"), common.Hash(sha256.Sum256(allocs)))
}

func TestL1RequestQueues(t *testing.T) {
	addr := params.WithdrawalQueueAddress
	storage := map[common.Hash]common.Hash{{1}: {2}}
	alloc := types.GenesisAlloc{addr: {Nonce: 3, Balance: big.NewInt(10), Storage: storage}}
	cfg := &params.ChainConfig{LondonBlock: big.NewInt(0)}
	genesis.InstallL1RequestQueues(cfg, alloc)
	require.Nil(t, alloc[addr].Code)
	require.Len(t, alloc, 1)

	cfg.PragueTime = new(uint64)
	genesis.InstallL1RequestQueues(cfg, alloc)
	require.Equal(t, types.Account{Code: params.WithdrawalQueueCode, Nonce: 3, Balance: big.NewInt(10), Storage: storage}, alloc[addr])
	require.Equal(t, types.Account{Code: params.ConsolidationQueueCode, Nonce: 1, Balance: big.NewInt(0)}, alloc[params.ConsolidationQueueAddress])
	require.NotContains(t, alloc, params.BuilderDepositAddress)
	require.NotContains(t, alloc, params.BuilderExitAddress)

	cfg.AmsterdamTime = new(uint64)
	genesis.InstallL1RequestQueues(cfg, alloc)
	require.Equal(t, types.Account{Code: params.BuilderDepositCode, Nonce: 1, Balance: big.NewInt(0)}, alloc[params.BuilderDepositAddress])
	require.Equal(t, types.Account{Code: params.BuilderExitCode, Nonce: 1, Balance: big.NewInt(0)}, alloc[params.BuilderExitAddress])
}
