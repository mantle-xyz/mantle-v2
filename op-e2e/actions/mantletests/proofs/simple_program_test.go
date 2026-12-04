package proofs

import (
	"testing"

	actions "github.com/ethereum-optimism/optimism/op-e2e/actions/helpers"
	"github.com/ethereum-optimism/optimism/op-e2e/actions/mantletests/proofs/helpers"
	"github.com/ethereum/go-ethereum/common"
)

// A valid claim and a different root at the same height exercise the same native host inputs.
func TestMantleKonaClaims(gt *testing.T) {
	t := actions.NewDefaultTesting(gt)
	env := helpers.NewL2ProofEnv(t, &helpers.TestCfg[any]{Hardfork: helpers.MantleArsia}, helpers.NewTestParams(), helpers.NewBatcherCfg())
	env.RunFaultProofProgram(t, 0, helpers.ExpectNoError())
	env.RunFaultProofProgram(t, 0, helpers.ExpectError(helpers.ErrClaimNotValid), helpers.WithL2Claim(common.HexToHash("0xdeadbeef")))
}
