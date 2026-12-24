package opcm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/standard"
)

func TestNewDeployImplementationsScript(t *testing.T) {
	scripts, state := opGenesis(t)
	output := deployImplementations(t, scripts)
	require.NotEmpty(t, state.Allocs.Accounts[output.Opcm].Code)
}
func deployImplementations(t *testing.T, scripts *Scripts) DeployImplementationsOutput {
	t.Helper()
	deployment, err := scripts.DeploySuperchain.Run(DeploySuperchainInput{
		Paused:   false,
		Guardian: common.Address{2}, ProtocolVersionsOwner: common.Address{3}, SuperchainProxyAdminOwner: common.Address{4},
		RecommendedProtocolVersion: opparams.ProtocolVersion{1}, RequiredProtocolVersion: opparams.ProtocolVersion{2},
	})
	require.NoError(t, err)
	mipsVersion := int64(standard.MIPSVersion)
	output, err := scripts.DeployImplementations.Run(DeployImplementationsInput{
		WithdrawalDelaySeconds:          big.NewInt(1),
		MinProposalSizeBytes:            big.NewInt(2),
		ChallengePeriodSeconds:          big.NewInt(3),
		ProofMaturityDelaySeconds:       big.NewInt(4),
		DisputeGameFinalityDelaySeconds: big.NewInt(5),
		MipsVersion:                     big.NewInt(mipsVersion),
		DevFeatureBitmap:                common.Hash{},
		FaultGameV2MaxGameDepth:         big.NewInt(73),
		FaultGameV2SplitDepth:           big.NewInt(30),
		FaultGameV2ClockExtension:       big.NewInt(10800),
		FaultGameV2MaxClockDuration:     big.NewInt(302400),
		SuperchainConfigProxy:           deployment.SuperchainConfigProxy,
		ProtocolVersionsProxy:           deployment.ProtocolVersionsProxy,
		SuperchainProxyAdmin:            deployment.SuperchainProxyAdmin,
		L1ProxyAdminOwner:               common.BigToAddress(big.NewInt(13)),
		Challenger:                      common.BigToAddress(big.NewInt(14)),
	})

	require.NoError(t, err)
	return output
}
