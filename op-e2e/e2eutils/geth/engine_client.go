package geth

import (
	"context"

	"github.com/ethereum/go-ethereum/beacon/engine"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
)

// EngineClient drives the same L1 Engine API over in-process and authenticated RPC.
// Both geth versions accept two RPC arguments to forkchoiceUpdatedV4 (no custody update).
type EngineClient struct {
	inner     *rpc.Client
	inProcess bool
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

// Use the wire names while the two geth versions expose different fields in Go.
func (e *EngineClient) ForkchoiceUpdatedV4(ctx context.Context, fs engine.ForkchoiceStateV1, pa *engine.PayloadAttributes, targetGasLimit uint64) (engine.ForkChoiceResponse, error) {
	var attrs *payloadAttributesV4
	if pa != nil {
		attrs = &payloadAttributesV4{
			Timestamp:             hexutil.Uint64(pa.Timestamp),
			Random:                pa.Random,
			SuggestedFeeRecipient: pa.SuggestedFeeRecipient,
			Withdrawals:           pa.Withdrawals,
			BeaconRoot:            pa.BeaconRoot,
			SlotNumber:            (*hexutil.Uint64)(pa.SlotNumber),
			TargetGasLimit:        hexutil.Uint64(targetGasLimit),
		}
		if e.inProcess {
			// Mantle op-geth reads gasLimit, upstream geth reads targetGasLimit.
			attrs.GasLimit = &attrs.TargetGasLimit
		}
	}
	var res engine.ForkChoiceResponse
	err := e.inner.CallContext(ctx, &res, "engine_forkchoiceUpdatedV4", fs, attrs)
	return res, err
}

type payloadAttributesV4 struct {
	Timestamp             hexutil.Uint64      `json:"timestamp"`
	Random                common.Hash         `json:"prevRandao"`
	SuggestedFeeRecipient common.Address      `json:"suggestedFeeRecipient"`
	Withdrawals           []*types.Withdrawal `json:"withdrawals"`
	BeaconRoot            *common.Hash        `json:"parentBeaconBlockRoot"`
	SlotNumber            *hexutil.Uint64     `json:"slotNumber"`
	GasLimit              *hexutil.Uint64     `json:"gasLimit,omitempty"`
	TargetGasLimit        hexutil.Uint64      `json:"targetGasLimit"`
}

func (e *EngineClient) getPayload(id engine.PayloadID, method string) (*engine.ExecutionPayloadEnvelope, error) {
	var result engine.ExecutionPayloadEnvelope
	if err := e.inner.CallContext(context.Background(), &result, method, id); err != nil {
		return nil, err
	}
	return &result, nil
}

func (e *EngineClient) GetPayloadV2(id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(id, "engine_getPayloadV2")
}

func (e *EngineClient) GetPayloadV3(id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(id, "engine_getPayloadV3")
}

func (e *EngineClient) GetPayloadV4(id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(id, "engine_getPayloadV4")
}

func (e *EngineClient) GetPayloadV5(id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(id, "engine_getPayloadV5")
}

func (e *EngineClient) GetPayloadV6(id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	return e.getPayload(id, "engine_getPayloadV6")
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
	var result engine.PayloadStatusV1
	if err := e.inner.CallContext(ctx, &result, "engine_newPayloadV5", data, versionedHashes, beaconRoot, executionRequests); err != nil {
		return engine.PayloadStatusV1{}, err
	}
	return result, nil
}
