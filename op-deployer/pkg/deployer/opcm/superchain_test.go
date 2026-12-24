package opcm

import (
	"context"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
)

func TestNewDeploySuperchainScript(t *testing.T) {
	scripts, state := opGenesis(t)
	output, err := scripts.DeploySuperchain.Run(DeploySuperchainInput{
		Guardian:                   common.BigToAddress(big.NewInt(1)),
		ProtocolVersionsOwner:      common.BigToAddress(big.NewInt(2)),
		SuperchainProxyAdminOwner:  common.BigToAddress(big.NewInt(3)),
		Paused:                     true,
		RecommendedProtocolVersion: opparams.ProtocolVersion{1},
		RequiredProtocolVersion:    opparams.ProtocolVersion{2},
	})
	require.NoError(t, err)
	require.NotEmpty(t, state.Allocs.Accounts[output.SuperchainConfigProxy].Code)
}

func TestNewDeploySuperchainScriptForge(t *testing.T) {
	dir := os.Getenv("OP_INTEROP_ARTIFACTS")
	if dir == "" {
		t.Skip("requires an OP project containing DeploySuperchain")
	}
	forgeClient, err := forge.NewStandardClient(dir)
	require.NoError(t, err)
	forgeClient.FsPermissions = []forge.FsPermission{forge.ArtifactsReadPermission}

	deploySuperchain := NewDeploySuperchainForgeCaller(forgeClient)
	output, _, err := deploySuperchain(context.Background(), DeploySuperchainInput{
		Guardian:                   common.BigToAddress(big.NewInt(1)),
		ProtocolVersionsOwner:      common.BigToAddress(big.NewInt(2)),
		SuperchainProxyAdminOwner:  common.BigToAddress(big.NewInt(3)),
		Paused:                     true,
		RecommendedProtocolVersion: opparams.ProtocolVersion{1},
		RequiredProtocolVersion:    opparams.ProtocolVersion{2},
	})

	require.NoError(t, err)
	require.NotNil(t, output)
}
