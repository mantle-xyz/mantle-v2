package opcm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func TestNewDeployAlphabetVMScript(t *testing.T) {
	scripts, state := opGenesis(t)
	output, err := scripts.DeployAlphabetVM.Run(DeployAlphabetVMInput{
		AbsolutePrestate: common.BigToHash(big.NewInt(1)),
		PreimageOracle:   common.BigToAddress(big.NewInt(2)),
	})
	require.NoError(t, err)
	require.NotEmpty(t, state.Allocs.Accounts[output.AlphabetVM].Code)
}
