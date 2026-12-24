package sysgo

import (
	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/stack"
	"github.com/ethereum-optimism/optimism/op-node/rollup/engine"
)

// Both the local execution engine and sync-tester support EL sync past finalization.
const l2EngineKind = engine.Reth

type L2ELNode interface {
	hydrate(system stack.ExtensibleSystem)
	stack.Lifecycle
	UserRPC() string
	EngineRPC() string
	JWTPath() string
}

type L2ELConfig struct {
	SupervisorID *stack.SupervisorID
}

func L2ELWithSupervisor(supervisorID stack.SupervisorID) L2ELOption {
	return L2ELOptionFn(func(p devtest.P, id stack.L2ELNodeID, cfg *L2ELConfig) {
		cfg.SupervisorID = &supervisorID
	})
}

type L2ELOption interface {
	Apply(p devtest.P, id stack.L2ELNodeID, cfg *L2ELConfig)
}

// WithGlobalL2ELOption applies the L2ELOption to all L2ELNode instances in this orchestrator
func WithGlobalL2ELOption(opt L2ELOption) stack.Option[*Orchestrator] {
	return stack.BeforeDeploy(func(o *Orchestrator) {
		o.l2ELOptions = append(o.l2ELOptions, opt)
	})
}

type L2ELOptionFn func(p devtest.P, id stack.L2ELNodeID, cfg *L2ELConfig)

var _ L2ELOption = L2ELOptionFn(nil)

func (fn L2ELOptionFn) Apply(p devtest.P, id stack.L2ELNodeID, cfg *L2ELConfig) {
	fn(p, id, cfg)
}

// L2ELOptionBundle a list of multiple L2ELOption, to all be applied in order.
type L2ELOptionBundle []L2ELOption

var _ L2ELOption = L2ELOptionBundle(nil)

func (l L2ELOptionBundle) Apply(p devtest.P, id stack.L2ELNodeID, cfg *L2ELConfig) {
	for _, opt := range l {
		p.Require().NotNil(opt, "cannot Apply nil L2ELOption")
		opt.Apply(p, id, cfg)
	}
}

// externalL2EL exposes a read-only RPC endpoint to sync-tester. The
// orchestrator neither controls its lifecycle nor has its Engine API credentials.
type externalL2EL struct {
	id       stack.L2ELNodeID
	endpoint string
}

func (n *externalL2EL) Start()            {}
func (n *externalL2EL) Stop()             {}
func (n *externalL2EL) UserRPC() string   { return n.endpoint }
func (n *externalL2EL) EngineRPC() string { return "" }
func (n *externalL2EL) JWTPath() string   { return "" }
func (n *externalL2EL) hydrate(system stack.ExtensibleSystem) {
	hydrateL2EL(system, n.id, n.endpoint, nil, "")
}

func WithExtL2Node(id stack.L2ELNodeID, elRPCEndpoint string) stack.Option[*Orchestrator] {
	return stack.AfterDeploy(func(orch *Orchestrator) {
		node := &externalL2EL{id: id, endpoint: elRPCEndpoint}
		orch.P().Require().True(orch.l2ELs.SetIfMissing(id, node), "must not already exist")
	})
}
