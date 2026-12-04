package preinterop

import (
	"testing"
	"time"

	"github.com/ethereum-optimism/optimism/op-devstack/dsl/contract"
	"github.com/ethereum-optimism/optimism/op-service/txintent/bindings"
	"github.com/ethereum/go-ethereum/common"

	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/presets"
)

func TestProposer(gt *testing.T) {
	gt.Skip("TODO(#16166): Re-enable once the supervisor endpoint supports super roots before interop")
	t := devtest.SerialT(gt)
	sys := presets.NewSimpleInterop(t)

	dgf := sys.DisputeGameFactory()

	initialCount := contract.Read(dgf.GameCount())
	t.Require().Eventually(func() bool {
		return contract.Read(dgf.GameCount()).Cmp(initialCount) > 0
	}, 10*time.Minute, 5*time.Second)
	game := contract.Read(dgf.GameAtIndex(initialCount))
	fdg := bindings.NewFaultDisputeGame(bindings.WithClient(sys.L1EL.EthClient()), bindings.WithTo(game.Proxy), bindings.WithTest(t))
	rootClaim := contract.Read(fdg.ClaimData(common.Big0)).Claim
	l2SequenceNumber := contract.Read(fdg.L2SequenceNumber()).Uint64()

	superRoot := sys.Supervisor.FetchSuperRootAtTimestamp(l2SequenceNumber)
	t.Require().Equal(superRoot.SuperRoot[:], rootClaim[:])
}
