package opcm

import (
	"context"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts"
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
	tmpDir := t.TempDir()

	embeddedArtifactsFS, err := artifacts.ExtractEmbedded(tmpDir)
	require.NoError(t, err)

	forgeClient, err := forge.NewStandardClient(fmt.Sprintf("%v", embeddedArtifactsFS))
	require.NoError(t, err)

	deploySuperchain := NewDeploySuperchainForgeCaller(forgeClient)
	output, recompiled, err := deploySuperchain(context.Background(), DeploySuperchainInput{
		Guardian:                   common.BigToAddress(big.NewInt(1)),
		ProtocolVersionsOwner:      common.BigToAddress(big.NewInt(2)),
		SuperchainProxyAdminOwner:  common.BigToAddress(big.NewInt(3)),
		Paused:                     true,
		RecommendedProtocolVersion: opparams.ProtocolVersion{1},
		RequiredProtocolVersion:    opparams.ProtocolVersion{2},
	})

	require.NoError(t, err)
	require.False(t, recompiled)
	require.NotNil(t, output)
}
