package superutil

import (
	"fmt"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-core/superchain/bundle"
)

// LoadOPStackChainConfigFromChainID returns the execution parameters for
// an OP registry network. It does not select Mantle fork overrides.
func LoadOPStackChainConfigFromChainID(chainID uint64) (*opparams.ChainConfig, error) {
	chain, err := bundle.GetChain(chainID)
	if err != nil {
		return nil, fmt.Errorf("unable to get chain %d from superchain registry: %w", chainID, err)
	}
	chainCfg, err := chain.Config()
	if err != nil {
		return nil, fmt.Errorf("unable to retrieve chain %d config: %w", chainID, err)
	}
	return chainCfg.OpChainConfig(), nil
}
