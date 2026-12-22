package pipeline

import (
	"fmt"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
)

func PreinstallMantleL1DevGenesis(env *Env, intent *state.Intent, st *state.State) error {
	lgr := env.Logger.New("stage", "preinstall-l1-dev-genesis")
	lgr.Info("Adding mantle preinstalls to L1 dev genesis")

	if env.Genesis == nil || env.MantleScripts == nil || env.MantleScripts.SetPreinstalls == nil {
		return fmt.Errorf("missing Mantle L1 genesis environment")
	}
	if err := env.MantleScripts.SetPreinstalls(); err != nil {
		return fmt.Errorf("failed to add mantle preinstalls to L1 dev state: %w", err)
	}
	env.Genesis.Wipe(env.Deployer)

	return nil
}
