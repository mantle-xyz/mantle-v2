package geth

import (
	"context"
	"fmt"

	"github.com/ethereum/go-ethereum/beacon/engine"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
)

// EngineClient drives the same L1 Engine API over in-process and authenticated RPC.
type EngineClient struct {
	inner *rpc.Client
}

func NewEngineClient(c *rpc.Client) *EngineClient {
	return &EngineClient{inner: c}
}

func (e *EngineClient) Close() { e.inner.Close() }

var _ EngineAPI = (*EngineClient)(nil)

func (e *EngineClient) forkchoiceUpdated(ctx context.Context, fs engine.ForkchoiceStateV1, pa *engine.PayloadAttributes, method string) (engine.ForkChoiceResponse, error) {
	var x engine.ForkChoiceResponse
	if err := e.inner.CallContext(ctx, &x, method, fs, pa); err != nil {
		return engine.ForkChoiceResponse{}, err
	}
	return x, nil
}

func (e *EngineClient) ForkchoiceUpdatedV2(ctx context.Context, fs engine.ForkchoiceStateV1, pa *engine.PayloadAttributes) (engine.ForkChoiceResponse, error) {
	return e.forkchoiceUpdated(ctx, fs, pa, "engine_forkchoiceUpdatedV2")
}

func (e *EngineClient) ForkchoiceUpdatedV3(ctx context.Context, fs engine.ForkchoiceStateV1, pa *engine.PayloadAttributes) (engine.ForkChoiceResponse, error) {
	return e.forkchoiceUpdated(ctx, fs, pa, "engine_forkchoiceUpdatedV3")
}

func (e *EngineClient) ForkchoiceUpdatedV4(ctx context.Context, fs engine.ForkchoiceStateV1, pa *engine.PayloadAttributes) (engine.ForkChoiceResponse, error) {
	return e.forkchoiceUpdated(ctx, fs, pa, "engine_forkchoiceUpdatedV4")
}

func (e *EngineClient) getPayload(ctx context.Context, id engine.PayloadID, method string) (*engine.ExecutionPayloadEnvelope, error) {
	var result engine.ExecutionPayloadEnvelope
	if err := e.inner.CallContext(ctx, &result, method, id); err != nil {
		return nil, err
	}
	return &result, nil
}

func (e *EngineClient) GetPayloadV2(ctx context.Context, id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(ctx, id, "engine_getPayloadV2")
}

func (e *EngineClient) GetPayloadV3(ctx context.Context, id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(ctx, id, "engine_getPayloadV3")
}

func (e *EngineClient) GetPayloadV4(ctx context.Context, id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(ctx, id, "engine_getPayloadV4")
}

func (e *EngineClient) GetPayloadV5(ctx context.Context, id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(ctx, id, "engine_getPayloadV5")
}

func (e *EngineClient) GetPayloadV6(ctx context.Context, id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	envelope, err := e.getPayload(ctx, id, "engine_getPayloadV6")
	if err != nil {
		return nil, err
	}
	if len(envelope.ExecutionPayload.BlockAccessList) == 0 {
		return nil, fmt.Errorf("payload %s missing blockAccessList", envelope.ExecutionPayload.BlockHash)
	}
	return envelope, nil
}

func (e *EngineClient) NewPayloadV2(ctx context.Context, data engine.ExecutableData) (engine.PayloadStatusV1, error) {
	var result engine.PayloadStatusV1
	if err := e.inner.CallContext(ctx, &result, "engine_newPayloadV2", data); err != nil {
		return engine.PayloadStatusV1{}, err
	}
	return result, nil
}

func (e *EngineClient) NewPayloadV3(ctx context.Context, data engine.ExecutableData, versionedHashes []common.Hash, beaconRoot *common.Hash) (engine.PayloadStatusV1, error) {
	var result engine.PayloadStatusV1
	if err := e.inner.CallContext(ctx, &result, "engine_newPayloadV3", data, versionedHashes, beaconRoot); err != nil {
		return engine.PayloadStatusV1{}, err
	}
	return result, nil
}

func (e *EngineClient) NewPayloadV4(ctx context.Context, data engine.ExecutableData, versionedHashes []common.Hash, beaconRoot *common.Hash, executionRequests []hexutil.Bytes) (engine.PayloadStatusV1, error) {
	var result engine.PayloadStatusV1
	if err := e.inner.CallContext(ctx, &result, "engine_newPayloadV4", data, versionedHashes, beaconRoot, executionRequests); err != nil {
		return engine.PayloadStatusV1{}, err
	}
	return result, nil
}

func (e *EngineClient) NewPayloadV5(ctx context.Context, data engine.ExecutableData, versionedHashes []common.Hash, beaconRoot *common.Hash, executionRequests []hexutil.Bytes) (engine.PayloadStatusV1, error) {
	if len(data.BlockAccessList) == 0 {
		return engine.PayloadStatusV1{}, fmt.Errorf("payload %s missing blockAccessList", data.BlockHash)
	}
	var result engine.PayloadStatusV1
	if err := e.inner.CallContext(ctx, &result, "engine_newPayloadV5", data, versionedHashes, beaconRoot, executionRequests); err != nil {
		return engine.PayloadStatusV1{}, err
	}
	return result, nil
}
