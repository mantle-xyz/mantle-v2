package presets

import (
	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/dsl"
	"github.com/ethereum-optimism/optimism/op-devstack/stack"
	"github.com/ethereum-optimism/optimism/op-devstack/stack/match"
	"github.com/ethereum-optimism/optimism/op-devstack/sysgo"
)

// MantleMixedEL identifies the in-process geth (B) and baseline reth (C) by node ID.
type MantleMixedEL struct {
	*MantleMinimal
	L2ELB, L2ELC  *dsl.L2ELNode
	L2CLB, L2CLC  *dsl.L2CLNode
	TestSequencer *dsl.TestSequencer
}

func WithMantleMixedEL() stack.CommonOption {
	return stack.MakeCommon(sysgo.MantleMixedELSystem())
}

func NewMantleMixedEL(t devtest.T) *MantleMixedEL {
	base := NewMantleMinimal(t)
	ids := sysgo.NewDefaultMantleSingleChainTwoVerifiersSystemIDs(sysgo.DefaultL1ID, sysgo.DefaultL2AID)
	l2 := base.system.L2Network(ids.L2)
	return &MantleMixedEL{
		MantleMinimal: base,
		L2ELB:         dsl.NewL2ELNode(l2.L2ELNode(ids.L2ELB), base.ControlPlane),
		L2ELC:         dsl.NewL2ELNode(l2.L2ELNode(ids.L2ELC), base.ControlPlane),
		L2CLB:         dsl.NewL2CLNode(l2.L2CLNode(ids.L2CLB), base.ControlPlane),
		L2CLC:         dsl.NewL2CLNode(l2.L2CLNode(ids.L2CLC), base.ControlPlane),
		TestSequencer: dsl.NewTestSequencer(base.system.TestSequencer(match.FirstTestSequencer)),
	}
}
