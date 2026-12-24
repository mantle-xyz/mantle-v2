package opcm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/standard"
)

func TestNewDeployMIPSScript(t *testing.T) {
	scripts, state := opGenesis(t)
	mipsVersion := int64(standard.MIPSVersion)
	output, err := scripts.DeployMIPS.Run(DeployMIPS2Input{
		PreimageOracle: common.Address{'P'},
		MipsVersion:    big.NewInt(mipsVersion),
	})
	require.NoError(t, err)
	require.NotEmpty(t, state.Allocs.Accounts[output.MipsSingleton].Code)
}
