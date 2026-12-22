package deployer

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/opcm"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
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
	require.NoError(t, checkNoL1DeployerPrefund(intent, sender))
	intent.L1DevGenesisParams = &state.L1DevGenesisParams{Prefund: map[common.Address]*hexutil.U256{common.Address{2}: new(hexutil.U256)}}
	require.NoError(t, checkNoL1DeployerPrefund(intent, sender))
	intent.L1DevGenesisParams.Prefund[sender] = new(hexutil.U256)
	require.ErrorContains(t, checkNoL1DeployerPrefund(intent, sender), sender.Hex())
}
