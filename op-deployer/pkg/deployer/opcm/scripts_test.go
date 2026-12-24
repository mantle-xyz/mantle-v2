package opcm

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewScripts(t *testing.T) {
	t.Run("should not fail with current versions of script contracts", func(t *testing.T) {
		scripts, _ := opGenesis(t)
		// And we just make sure we have all the scripts loaded
		require.NotNil(t, scripts.DeployImplementations)
		require.NotNil(t, scripts.DeploySuperchain)
		require.NotNil(t, scripts.DeployAlphabetVM)
		require.NotNil(t, scripts.DeployAltDA)
		require.NotNil(t, scripts.DeployDisputeGame)
		require.NotNil(t, scripts.DeployMIPS)
	})
}
