package sysgo

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/geth"
	"github.com/ethereum/go-ethereum/beacon/engine"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	gn "github.com/ethereum/go-ethereum/node"
	"github.com/ethereum/go-ethereum/rpc"
)

// maxBlockAccessLists bounds the payloads retained for NewPayloadV5 retries,
// including retries after later Seal steps fail.
const maxBlockAccessLists = 64

type engineClient struct {
	*geth.EngineClient
	inner *rpc.Client
	mu    sync.Mutex
	// blockAccessLists carries the EIP-7928 block access list from GetPayloadV6 (which
	// receives it) to NewPayloadV5 (which must send it back). Keep entries after
	// submission so the same payload can be retried after an RPC error or a failure
	// later in Seal. balOrder bounds both submitted and discarded builds with FIFO
	// eviction, so retention does not depend on a job completing successfully.
	blockAccessLists map[common.Hash]hexutil.Bytes
	balOrder         []common.Hash
}

// putBlockAccessList records a block access list for later submission, evicting the
// oldest entries once the buffer is full. Callers must not hold e.mu.
func (e *engineClient) putBlockAccessList(blockHash common.Hash, bal hexutil.Bytes) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.blockAccessLists[blockHash]; !ok {
		e.balOrder = append(e.balOrder, blockHash)
	}
	e.blockAccessLists[blockHash] = bal
	for len(e.balOrder) > maxBlockAccessLists {
		oldest := e.balOrder[0]
		e.balOrder = e.balOrder[1:]
		delete(e.blockAccessLists, oldest)
	}
}

// getBlockAccessList returns the recorded block access list without consuming it.
func (e *engineClient) getBlockAccessList(blockHash common.Hash) (hexutil.Bytes, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	bal, ok := e.blockAccessLists[blockHash]
	return bal, ok
}

func dialEngine(ctx context.Context, endpoint string, jwtSecret [32]byte) (*engineClient, error) {
	engineCl, err := rpc.DialOptions(ctx, endpoint, rpc.WithHTTPAuth(gn.NewJWTAuth(jwtSecret)))
	if err != nil {
		return nil, err
	}
	return &engineClient{
		EngineClient:     geth.NewEngineClient(engineCl),
		inner:            engineCl,
		blockAccessLists: make(map[common.Hash]hexutil.Bytes),
	}, nil
}

var _ geth.EngineAPI = (*engineClient)(nil)

// Preserve the access list separately while the root module still uses op-geth,
// whose ExecutableData drops it. The external Amsterdam EL must always supply it.
func (e *engineClient) GetPayloadV6(id engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error) {
	var raw json.RawMessage
	if err := e.inner.CallContext(context.Background(), &raw, "engine_getPayloadV6", id); err != nil {
		return nil, err
	}
	var envelope engine.ExecutionPayloadEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	var fields struct {
		Payload struct {
			BlockAccessList *hexutil.Bytes `json:"blockAccessList"`
		} `json:"executionPayload"`
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	hash := envelope.ExecutionPayload.BlockHash
	if fields.Payload.BlockAccessList == nil {
		return nil, fmt.Errorf("payload %s missing blockAccessList", hash)
	}
	e.putBlockAccessList(hash, *fields.Payload.BlockAccessList)
	return &envelope, nil
}

func (e *engineClient) NewPayloadV5(ctx context.Context, data engine.ExecutableData, versionedHashes []common.Hash, beaconRoot *common.Hash, executionRequests []hexutil.Bytes) (engine.PayloadStatusV1, error) {
	var result engine.PayloadStatusV1
	payload, err := e.newExecutableDataV5(data)
	if err != nil {
		return engine.PayloadStatusV1{}, err
	}
	if err := e.inner.CallContext(ctx, &result, "engine_newPayloadV5", payload, versionedHashes, beaconRoot, executionRequests); err != nil {
		return engine.PayloadStatusV1{}, err
	}
	return result, nil
}

func (e *engineClient) newExecutableDataV5(data engine.ExecutableData) (map[string]json.RawMessage, error) {
	payloadJSON, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(payloadJSON, &payload); err != nil {
		return nil, err
	}
	blockAccessList, ok := e.getBlockAccessList(data.BlockHash)
	if !ok {
		return nil, fmt.Errorf("missing blockAccessList for payload %s (not retrieved by this client "+
			"or evicted from the %d-entry cache)", data.BlockHash, maxBlockAccessLists)
	}
	blockAccessListJSON, err := json.Marshal(blockAccessList)
	if err != nil {
		return nil, err
	}
	payload["blockAccessList"] = blockAccessListJSON
	return payload, nil
}
