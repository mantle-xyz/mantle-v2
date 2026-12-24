package sysgo

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/geth"
	"github.com/ethereum/go-ethereum/beacon/engine"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"
)

type retryPayloadEngine struct {
	firstError  error
	firstStatus string
	called      bool
	payloads    chan map[string]json.RawMessage
}

func (s *retryPayloadEngine) GetPayloadV6(id engine.PayloadID) engine.ExecutionPayloadEnvelope {
	data := &engine.ExecutableData{BlockHash: common.HexToHash("0x1234"), BaseFeePerGas: big.NewInt(1), Transactions: [][]byte{}}
	if id[0] != 0 {
		data.BlockAccessList = []byte{0xc0} // RLP of an empty access list
	}
	return engine.ExecutionPayloadEnvelope{ExecutionPayload: data, BlockValue: new(big.Int)}
}

func (s *retryPayloadEngine) NewPayloadV5(_ context.Context, payload map[string]json.RawMessage, _ []common.Hash, _ *common.Hash, _ []hexutil.Bytes) (engine.PayloadStatusV1, error) {
	s.payloads <- payload
	if !s.called {
		s.called = true
		return engine.PayloadStatusV1{Status: s.firstStatus}, s.firstError
	}
	return engine.PayloadStatusV1{Status: engine.VALID}, nil
}

func TestEngineClientNewPayloadV5Retry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		err    error
	}{
		{name: "after_rpc_error", err: errors.New("temporary engine failure")},
		{name: "after_syncing", status: engine.SYNCING},
		// A later Seal step (blob storage or forkchoice update) may fail even
		// after newPayload returned VALID, requiring the same payload again.
		{name: "after_valid", status: engine.VALID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := rpc.NewServer()
			t.Cleanup(server.Stop)
			backend := &retryPayloadEngine{
				firstError: tc.err, firstStatus: tc.status,
				payloads: make(chan map[string]json.RawMessage, 2),
			}
			require.NoError(t, server.RegisterName("engine", backend))
			client := rpc.DialInProc(server)
			t.Cleanup(client.Close)
			e := geth.NewEngineClient(client)

			_, err := e.GetPayloadV6(t.Context(), engine.PayloadID{})
			require.ErrorContains(t, err, "missing blockAccessList")
			envelope, err := e.GetPayloadV6(t.Context(), engine.PayloadID{1})
			require.NoError(t, err)
			data := *envelope.ExecutionPayload
			bal := hexutil.Bytes{0xc0}
			require.Equal(t, bal, hexutil.Bytes(data.BlockAccessList))
			root := common.Hash{}
			status, err := e.NewPayloadV5(context.Background(), data, []common.Hash{}, &root, []hexutil.Bytes{})
			if tc.err != nil {
				require.EqualError(t, err, tc.err.Error())
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.status, status.Status)
			}
			first := <-backend.payloads

			status, err = e.NewPayloadV5(context.Background(), data, []common.Hash{}, &root, []hexutil.Bytes{})
			require.NoError(t, err, "retry must reach the engine with the original BAL")
			require.Equal(t, engine.VALID, status.Status)
			second := <-backend.payloads
			require.Equal(t, first, second, "retry must send the same payload")
			var receivedBAL hexutil.Bytes
			require.NoError(t, json.Unmarshal(second["blockAccessList"], &receivedBAL))
			require.Equal(t, bal, receivedBAL)
		})
	}
}

func TestEngineClientNewPayloadV5RequiresBlockAccessList(t *testing.T) {
	server := rpc.NewServer()
	t.Cleanup(server.Stop)
	e := geth.NewEngineClient(rpc.DialInProc(server))
	t.Cleanup(e.Close)
	_, err := e.NewPayloadV5(t.Context(), engine.ExecutableData{}, nil, nil, nil)
	require.ErrorContains(t, err, "missing blockAccessList")
}

type forkchoiceEngine struct {
	attrs chan *map[string]json.RawMessage
}

func (s *forkchoiceEngine) ForkchoiceUpdatedV4(_ engine.ForkchoiceStateV1, attrs *map[string]json.RawMessage) engine.ForkChoiceResponse {
	s.attrs <- attrs
	return engine.ForkChoiceResponse{}
}

func TestEngineClientForkchoiceUpdatedV4(t *testing.T) {
	server := rpc.NewServer()
	t.Cleanup(server.Stop)
	backend := &forkchoiceEngine{attrs: make(chan *map[string]json.RawMessage, 1)}
	require.NoError(t, server.RegisterName("engine", backend))
	e := geth.NewEngineClient(rpc.DialInProc(server))
	t.Cleanup(e.Close)

	slot, gasLimit := uint64(2), uint64(30_000_000)
	attrs := &engine.PayloadAttributes{SlotNumber: &slot, TargetGasLimit: &gasLimit}
	_, err := e.ForkchoiceUpdatedV4(t.Context(), engine.ForkchoiceStateV1{}, attrs)
	require.NoError(t, err)
	got := <-backend.attrs
	require.NotNil(t, got)
	require.JSONEq(t, `"0x2"`, string((*got)["slotNumber"]))
	require.JSONEq(t, `"0x1c9c380"`, string((*got)["targetGasLimit"]))
	require.NotContains(t, *got, "gasLimit")

	_, err = e.ForkchoiceUpdatedV4(t.Context(), engine.ForkchoiceStateV1{}, nil)
	require.NoError(t, err)
	require.Nil(t, <-backend.attrs, "a forkchoice-only update must not start a build")
}
