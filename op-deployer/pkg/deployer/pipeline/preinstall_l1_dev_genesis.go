package pipeline

import (
	"fmt"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
)

func PreinstallL1DevGenesis(env *Env, intent *state.Intent, st *state.State) error {
	lgr := env.Logger.New("stage", "preinstall-l1-dev-genesis")
	lgr.Info("Adding preinstalls to L1 dev genesis")

	if env.Genesis == nil || env.Scripts == nil || env.Scripts.SetPreinstalls == nil {
		return fmt.Errorf("missing L1 genesis environment")
	}
	if err := env.Scripts.SetPreinstalls(); err != nil {
		return fmt.Errorf("failed to add preinstalls to L1 dev state: %w", err)
	}
	env.Genesis.Wipe(env.Deployer)

	return nil
}
