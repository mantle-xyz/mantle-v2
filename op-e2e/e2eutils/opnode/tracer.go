package opnode

import (
	"context"
	"slices"
	"sync"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ethereum-optimism/optimism/op-node/node/tracer"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

type FnTracer struct {
	OnNewL1HeadFn        func(ctx context.Context, sig eth.L1BlockRef)
	OnUnsafeL2PayloadFn  func(ctx context.Context, from peer.ID, payload *eth.ExecutionPayloadEnvelope)
	OnPublishL2PayloadFn func(ctx context.Context, payload *eth.ExecutionPayloadEnvelope)
}

func (n *FnTracer) OnNewL1Head(ctx context.Context, sig eth.L1BlockRef) {
	if n.OnNewL1HeadFn != nil {
		n.OnNewL1HeadFn(ctx, sig)
	}
}

func (n *FnTracer) OnUnsafeL2Payload(ctx context.Context, from peer.ID, payload *eth.ExecutionPayloadEnvelope) {
	if n.OnUnsafeL2PayloadFn != nil {
		n.OnUnsafeL2PayloadFn(ctx, from, payload)
	}
}

func (n *FnTracer) OnPublishL2Payload(ctx context.Context, payload *eth.ExecutionPayloadEnvelope) {
	if n.OnPublishL2PayloadFn != nil {
		n.OnPublishL2PayloadFn(ctx, payload)
	}
}

var _ tracer.Tracer = (*FnTracer)(nil)

// PayloadTrace records the two ends of an unsafe sync path. Both callbacks
// can still be running when the test inspects the trace.
type PayloadTrace struct {
	mu                  sync.Mutex
	published, received []eth.BlockID
}

func (tr *PayloadTrace) Publisher() *FnTracer {
	return &FnTracer{OnPublishL2PayloadFn: func(_ context.Context, payload *eth.ExecutionPayloadEnvelope) {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		tr.published = append(tr.published, payload.ExecutionPayload.ID())
	}}
}

func (tr *PayloadTrace) Receiver() *FnTracer {
	return &FnTracer{OnUnsafeL2PayloadFn: func(_ context.Context, _ peer.ID, payload *eth.ExecutionPayloadEnvelope) {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		tr.received = append(tr.received, payload.ExecutionPayload.ID())
	}}
}

func (tr *PayloadTrace) Snapshot() (published, received []eth.BlockID) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return slices.Clone(tr.published), slices.Clone(tr.received)
}
