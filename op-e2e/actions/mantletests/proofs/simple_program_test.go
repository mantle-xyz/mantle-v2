package proofs

import (
	"testing"

	actions "github.com/ethereum-optimism/optimism/op-e2e/actions/helpers"
	"github.com/ethereum-optimism/optimism/op-e2e/actions/mantletests/proofs/helpers"
)

func TestMantleKonaGenesisClaim(gt *testing.T) {
	t := actions.NewDefaultTesting(gt)
	env := helpers.NewL2ProofEnv(t, &helpers.TestCfg[any]{Hardfork: helpers.MantleArsia}, helpers.NewTestParams(), helpers.NewBatcherCfg())
	env.RunFaultProofProgram(t, 0, helpers.ExpectNoError())
}
