package opcm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func TestNewDeployAltDAScript(t *testing.T) {
	scripts, state := opGenesis(t)
	output, err := scripts.DeployAltDA.Run(DeployAltDAInput{
		Salt:                     common.BigToHash(big.NewInt(1)),
		ProxyAdmin:               common.BigToAddress(big.NewInt(2)),
		ChallengeContractOwner:   common.BigToAddress(big.NewInt(3)),
		ChallengeWindow:          big.NewInt(4),
		ResolveWindow:            big.NewInt(5),
		BondSize:                 big.NewInt(6),
		ResolverRefundPercentage: big.NewInt(7),
	})
	require.NoError(t, err)
	require.NotEmpty(t, state.Allocs.Accounts[output.DataAvailabilityChallengeProxy].Code)
}
