package opcm

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/standard"
)

func TestDeployDisputeGame(t *testing.T) {
	scripts, state := opGenesis(t)
	vmAddr := deployImplementations(t, scripts).MipsSingleton
	for _, useV2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("useV2=%v", useV2), func(t *testing.T) {
			input := DeployDisputeGameInput{
				Release:                  "dev",
				UseV2:                    useV2,
				VmAddress:                vmAddr,
				GameKind:                 "PermissionedDisputeGame",
				GameType:                 1,
				AbsolutePrestate:         common.Hash{'A'},
				MaxGameDepth:             big.NewInt(int64(standard.DisputeMaxGameDepth)),
				SplitDepth:               big.NewInt(int64(standard.DisputeSplitDepth)),
				ClockExtension:           standard.DisputeClockExtension,
				MaxClockDuration:         standard.DisputeMaxClockDuration,
				DelayedWethProxy:         common.Address{'D'},
				AnchorStateRegistryProxy: common.Address{'A'},
				L2ChainId:                big.NewInt(69),
				Proposer:                 common.Address{'P'},
				Challenger:               common.Address{'C'},
			}

			output, err := scripts.DeployDisputeGame.Run(input)
			require.NoError(t, err)
			require.NotEmpty(t, state.Allocs.Accounts[output.DisputeGameImpl].Code)
		})
	}
}
