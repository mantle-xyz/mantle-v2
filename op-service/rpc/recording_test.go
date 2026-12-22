package rpc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/jsonrpc"
	"github.com/ethereum-optimism/optimism/op-service/metrics"
)

type recordingAPI struct{}

func (recordingAPI) Echo(s string) string { return s }

func TestRPCRecordingHTTP(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.MakeRPCMetrics("test", metrics.With(reg))
	h := NewHandler("test", WithRPCRecorder(m.NewRecorder("main")))
	t.Cleanup(h.Stop)
	require.NoError(t, h.AddAPI(rpc.API{Namespace: "test", Service: recordingAPI{}}))
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	c, err := client.NewRPC(ctx, log.New(), srv.URL, client.WithLazyDial(), client.WithRPCRecorder(m.NewRecorder("upstream")))
	require.NoError(t, err)
	t.Cleanup(c.Close)

	var result string
	require.NoError(t, c.CallContext(ctx, &result, "test_echo", "hello"))
	require.Equal(t, "hello", result)
	batch := []rpc.BatchElem{
		{Method: "test_echo", Args: []any{"batch"}, Result: &result},
		{Method: "bogus_unbounded", Result: new(string)},
	}
	require.NoError(t, c.BatchCallContext(ctx, batch))
	require.NoError(t, batch[0].Error)
	require.Equal(t, "batch", result)
	var rpcErr rpc.Error
	require.ErrorAs(t, batch[1].Error, &rpcErr)
	require.Equal(t, -32601, rpcErr.ErrorCode())

	families, err := reg.Gather()
	require.NoError(t, err)
	got := make(map[string]float64)
	for _, f := range families {
		if !strings.HasSuffix(f.GetName(), "_responses_total") {
			continue
		}
		for _, sample := range f.Metric {
			labels := make(map[string]string)
			for _, l := range sample.Label {
				labels[l.GetName()] = l.GetValue()
			}
			got[strings.Join([]string{f.GetName(), labels["rpc"], labels["method"], labels["error"]}, " ")] = sample.GetCounter().GetValue()
		}
	}
	require.Equal(t, map[string]float64{
		"test_rpc_client_responses_total upstream test_echo <nil>":            2,
		"test_rpc_server_responses_total main test_echo <nil>":                2,
		"test_rpc_client_responses_total upstream bogus_unbounded rpc_-32601": 1,
		"test_rpc_server_responses_total main unknown rpc_-32601":             1,
	}, got)
}

type serverCalls []jsonrpc.ServerCall

func (c *serverCalls) RecordIncoming(call jsonrpc.ServerCall) { *c = append(*c, call) }

func TestRPCRecordingBatchIDs(t *testing.T) {
	var calls serverCalls
	h := NewHandler("test", WithRPCRecorder(&calls))
	t.Cleanup(h.Stop)
	h.recordExchange([]byte(`[{"id":"1","method":"health_status","params":[]},
  {"method":"ignore"},{"id":1,"method":"rpc_modules"}]`),
		[]byte(`[{"id":1,"error":{"code":-32123}},{"id":"1","result":"v1"}]`), time.Second)
	code := -32123
	require.Equal(t, serverCalls{
		{Method: "rpc_modules", ErrorCode: &code, Duration: time.Second},
		{Method: "health_status", ParamsSize: 2, ResultSize: 4, Duration: time.Second},
	}, calls)
	calls = nil
	h.recordExchange([]byte(`[{"id":1,"method":"a"},{"id":1,"method":"b"}]`), []byte(`[{"id":1,"result":true}]`), time.Second)
	require.Empty(t, calls)
}

func TestRPCRecordingBehindAuth(t *testing.T) {
	var calls serverCalls
	h := NewHandler("test", WithJWTSecret(make([]byte, 32)), WithRPCRecorder(&calls))
	t.Cleanup(h.Stop)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"jsonrpc":"2.0","method":"health_status","id":1}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Empty(t, calls)
}
