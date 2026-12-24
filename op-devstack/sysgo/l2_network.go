package sysgo

import (
	"github.com/ethereum/go-ethereum/params"

	"github.com/ethereum-optimism/optimism/op-chain-ops/devkeys"
	opgenesis "github.com/ethereum-optimism/optimism/op-core/genesis"
	"github.com/ethereum-optimism/optimism/op-devstack/shim"
	"github.com/ethereum-optimism/optimism/op-devstack/stack"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

type L2Network struct {
	id             stack.L2NetworkID
	l1ChainID      eth.ChainID
	genesis        *opgenesis.Genesis
	externalConfig *params.ChainConfig // RPC-only networks have no local genesis.
	rollupCfg      *rollup.Config
	deployment     *L2Deployment
	keys           devkeys.Keys
}

func (c *L2Network) hydrate(system stack.ExtensibleSystem) {
	l1Net := system.L1Network(stack.L1NetworkID(c.l1ChainID))
	cfg := c.externalConfig
	if c.genesis != nil {
		cfg = c.genesis.Config.GethChainConfig()
	}
	sysL2Net := shim.NewL2Network(shim.L2NetworkConfig{
		NetworkConfig: shim.NetworkConfig{
			CommonConfig: shim.NewCommonConfig(system.T()),
			ChainConfig:  cfg,
		},
		ID:           c.id,
		RollupConfig: c.rollupCfg,
		Deployment:   c.deployment,
		Keys:         shim.NewKeyring(c.keys, system.T().Require()),
		Superchain:   nil,
		L1:           l1Net,
		Cluster:      nil,
	})
	system.AddL2Network(sysL2Net)
}
