package sysgo

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/params"

	"github.com/ethereum-optimism/optimism/op-devstack/stack"
	"github.com/ethereum-optimism/optimism/op-node/chaincfg"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/superutil"
	"github.com/ethereum-optimism/optimism/op-supervisor/supervisor/backend/depset"
)

// WithL2NetworkFromSuperchainRegistry creates an L2 network using the rollup config from the superchain registry
func WithL2NetworkFromSuperchainRegistry(l2NetworkID stack.L2NetworkID, networkName string) stack.Option[*Orchestrator] {
	return stack.BeforeDeploy(func(orch *Orchestrator) {
		p := orch.P().WithCtx(stack.ContextWithID(orch.P().Ctx(), l2NetworkID))
		require := p.Require()

		// Load the rollup config from the superchain registry
		rollupCfg, err := chaincfg.GetRollupConfig(networkName)
		require.NoError(err, "failed to load rollup config for network %s", networkName)

		genesis, err := registryGenesis(rollupCfg.L2ChainID.Uint64())
		require.NoError(err, "failed to load genesis config for network %s", networkName)

		// Create the L2 network
		l2Net := &L2Network{
			id:        l2NetworkID,
			l1ChainID: eth.ChainIDFromBig(rollupCfg.L1ChainID),
			genesis:   genesis,
			rollupCfg: rollupCfg,
			keys:      orch.keys,
		}

		require.True(orch.l2Nets.SetIfMissing(l2NetworkID.ChainID(), l2Net),
			fmt.Sprintf("must not already exist: %s", l2NetworkID))
	})
}

// Devstack still constructs a legacy core.Genesis. Keep the conversion
// here until the genesis migration and reject unsupported fork fields.
func registryGenesis(chainID uint64) (*core.Genesis, error) {
	cfg, err := superutil.LoadOPStackChainConfigFromChainID(chainID)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	executionCfg := new(params.ChainConfig)
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(executionCfg); err != nil {
		return nil, fmt.Errorf("decoding registry chain %d: %w", chainID, err)
	}
	return &core.Genesis{Config: executionCfg}, nil
}

// WithEmptyDepSet creates an L2 network using the rollup config from the superchain registry
func WithEmptyDepSet(l2NetworkID stack.L2NetworkID, networkName string) stack.Option[*Orchestrator] {
	return stack.Combine(
		WithL2NetworkFromSuperchainRegistry(l2NetworkID, networkName),
		stack.BeforeDeploy(func(orch *Orchestrator) {
			p := orch.P().WithCtx(stack.ContextWithID(orch.P().Ctx(), l2NetworkID))
			require := p.Require()

			// Check that chain config is available in registry
			chainCfg := chaincfg.ChainByName(networkName)
			require.NotNil(chainCfg, "chain config not found for network %s", networkName)

			// Create a minimal cluster with empty dependency set
			clusterID := stack.ClusterID(networkName)
			cluster := &Cluster{
				id:     clusterID,
				cfgset: depset.FullConfigSetMerged{},
			}

			orch.clusters.Set(clusterID, cluster)
		}),
	)
}
