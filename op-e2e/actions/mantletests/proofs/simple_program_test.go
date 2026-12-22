package proofs

import (
	"testing"

	actions "github.com/ethereum-optimism/optimism/op-e2e/actions/helpers"
	"github.com/ethereum-optimism/optimism/op-e2e/actions/mantletests/proofs/helpers"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func TestMantleKonaGenesisClaim(gt *testing.T) {
	t := actions.NewDefaultTesting(gt)
	env := helpers.NewL2ProofEnv(t, &helpers.TestCfg[any]{Hardfork: helpers.MantleArsia}, helpers.NewTestParams(), helpers.NewBatcherCfg())
	env.RunFaultProofProgram(t, 0, helpers.ExpectNoError())
}

func TestMantleKonaChildClaim(gt *testing.T) {
	t := actions.NewDefaultTesting(gt)
	env := helpers.NewL2ProofEnv(t, &helpers.TestCfg[any]{Hardfork: helpers.MantleArsia}, helpers.NewTestParams(), helpers.NewBatcherCfg())
	env.Sequencer.ActL2EmptyBlock(t)
	safe := env.BatchMineAndSync(t)
	require.Equal(t, uint64(1), safe.Number)
	require.Equal(t, safe.Hash, env.Engine.SafeHeader(t).Hash())

	output, err := env.Sequencer.RollupClient().OutputAtBlock(t.Ctx(), safe.Number)
	require.NoError(t, err)
	require.Equal(t, safe.Hash, output.BlockRef.Hash)
	root := common.Hash(output.OutputRoot)
	wrong := root
	wrong[0] ^= 1
	env.RunFaultProofProgram(t, safe.Number, helpers.ExpectNoError())
	env.RunFaultProofProgram(t, safe.Number, helpers.ExpectClaimMismatch(root), helpers.WithL2Claim(wrong))
}
