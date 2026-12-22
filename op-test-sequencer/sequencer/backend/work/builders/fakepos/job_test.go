package fakepos

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/geth"
	"github.com/ethereum-optimism/optimism/op-service/clock"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
	"github.com/ethereum-optimism/optimism/op-test-sequencer/sequencer/backend/work"
	"github.com/ethereum-optimism/optimism/op-test-sequencer/sequencer/seqtypes"
	"github.com/ethereum/go-ethereum/beacon/engine"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/stretchr/testify/require"
)

type emptyBeacon struct{}

func (emptyBeacon) StoreBlobsBundle(_ uint64, _ *engine.BlobsBundle) error { return nil }

func TestBuildCompetingL1Blocks(t *testing.T) {
	ctx := t.Context()
	const blockTime = 6
	genesis := core.DeveloperGenesisBlock(30_000_000, nil)
	cfg := *params.MergedTestChainConfig
	genesis.Config = &cfg
	genesis.Timestamp = 1_700_000_000
	amsterdam := genesis.Timestamp + 2*blockTime
	cfg.AmsterdamTime = &amsterdam

	// A stopped clock lets the test sequencer drive the EL one block at a time.
	c := clock.NewDeterministicClock(time.Unix(int64(genesis.Timestamp), 0))
	l1, _, err := geth.InitL1(blockTime, 20, genesis, c, t.TempDir(), emptyBeacon{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, l1.Close()) })
	require.NoError(t, l1.Node.Start())
	client := ethclient.NewClient(l1.Node.Attach())
	defer client.Close()
	opts := &work.ServiceOpts{StartOpts: &work.StartOpts{Log: testlog.Logger(t, log.LevelInfo), Jobs: work.NewJobRegistry()}}
	builder, err := NewBuilder(ctx, "l1", opts, &Config{
		ChainConfig: &cfg, BlockTime: blockTime, Backend: client, Beacon: emptyBeacon{},
		EngineAPI: geth.NewEngineClient(client.Client()), SafeDistance: 10, FinalizedDistance: 20,
	})
	require.NoError(t, err)

	parent, err := client.HeaderByNumber(ctx, big.NewInt(0))
	require.NoError(t, err)
	for _, name := range []string{"Osaka", "Amsterdam"} {
		t.Run(name, func(t *testing.T) {
			// Open both candidates before sealing either. Each job must keep its own payload.
			open := func() work.BuildJob {
				job, err := builder.NewJob(ctx, seqtypes.BuildOpts{Parent: parent.Hash()})
				require.NoError(t, err)
				t.Cleanup(job.Close)
				require.NoError(t, job.Open(ctx))
				return job
			}
			a, b := open(), open()
			seal := func(job work.BuildJob) *engine.ExecutableData {
				block, err := job.Seal(ctx)
				require.NoError(t, err)
				payload := block.(*FakePoSEnvelope).ExecutionPayload
				require.Equal(t, parent.Hash(), payload.ParentHash)
				require.Equal(t, parent.Time+blockTime, payload.Timestamp)
				require.Equal(t, name == "Amsterdam", payload.SlotNumber != nil)
				require.Equal(t, name == "Amsterdam", len(payload.BlockAccessList) > 0)
				if name == "Amsterdam" {
					require.Equal(t, uint64(2), *payload.SlotNumber)
					require.Equal(t, parent.GasLimit, payload.GasLimit)
				}
				head, err := client.HeaderByNumber(ctx, nil)
				require.NoError(t, err)
				require.Equal(t, block.ID().Hash, head.Hash())
				return payload
			}
			first, second := seal(a), seal(b)
			require.NotEqual(t, first.FeeRecipient, second.FeeRecipient)
			require.NotEqual(t, first.BlockHash, second.BlockHash)
		})
		if t.Failed() {
			return
		}
		parent, err = client.HeaderByNumber(ctx, nil)
		require.NoError(t, err)
	}

	// Let the automatic in-process proposer extend the winner of the last reorg.
	c.AdvanceTime(time.Duration(parent.Time-genesis.Timestamp) * time.Second)
	next := new(big.Int).Add(parent.Number, big.NewInt(1))
	require.Eventually(t, func() bool {
		c.AdvanceTime(time.Second)
		head, err := client.HeaderByNumber(ctx, next)
		return err == nil && head.ParentHash == parent.Hash()
	}, 5*time.Second, 20*time.Millisecond)
}

// stalledEngine models an Engine RPC that never replies during node shutdown.
type stalledEngine struct {
	geth.EngineAPI
	started chan struct{}
}

func (e *stalledEngine) HeaderByNumber(context.Context, *big.Int) (*types.Header, error) {
	return &types.Header{Number: new(big.Int)}, nil
}

func (e *stalledEngine) ForkchoiceUpdatedV4(ctx context.Context, _ engine.ForkchoiceStateV1, _ *engine.PayloadAttributes) (engine.ForkChoiceResponse, error) {
	close(e.started)
	<-ctx.Done()
	return engine.ForkChoiceResponse{}, ctx.Err()
}

func TestFakePoSStopCancelsForkchoice(t *testing.T) {
	c := clock.NewDeterministicClock(time.Unix(0, 0))
	cfg := *params.MergedTestChainConfig
	cfg.AmsterdamTime = new(uint64)
	el := &stalledEngine{started: make(chan struct{})}
	pos := geth.NewFakePoS(el, el, c, log.Root(), 6, 20, emptyBeacon{}, &cfg)
	require.NoError(t, pos.Start())
	require.True(t, c.WaitForNewPendingTaskWithTimeout(5*time.Second))
	c.AdvanceTime(time.Second)
	select {
	case <-el.started:
	case <-time.After(5 * time.Second):
		t.Fatal("forkchoice did not start")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- pos.Stop() }()
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not cancel the in-flight forkchoice request")
	}
}
