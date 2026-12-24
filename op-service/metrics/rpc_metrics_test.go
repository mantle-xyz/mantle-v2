package metrics

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	gocl "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-service/jsonrpc"
)

func TestNoopRPCMetrics(t *testing.T) {
	require.Nil(t, new(NoopRPCMetrics).NewRecorder("test"))
}

func TestRPCMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	factory := With(reg)
	m := MakeRPCMetrics("testservice", factory)
	rec := m.NewRecorder("foobar")

	ctx := context.Background()

	reqIn := jsonrpc.ServerCall{Method: "test_helloIn", ParamsSize: 18, ResultSize: 6, Duration: time.Millisecond}
	rec.RecordIncoming(reqIn)
	code := -123
	reqIn.ErrorCode = &code
	rec.RecordIncoming(reqIn)

	reqOut := jsonrpc.Message{Method: "test_helloOut", Params: json.RawMessage(`[42,"hello","world"]`)}
	rec.RecordOutgoing(ctx, reqOut)(ctx, jsonrpc.Response{Result: json.RawMessage(`"echo"`)})
	rec.RecordOutgoing(ctx, reqOut)(ctx, jsonrpc.Response{Error: &jsonrpc.Error{Code: -42}})

	data, err := reg.Gather()
	require.NoError(t, err)

	require.Len(t, data, 10)

	for _, d := range data {
		name := *d.Name
		if !strings.HasPrefix(name, "testservice_rpc_") {
			continue
		}
		name = strings.TrimPrefix(name, "testservice_rpc_")

		// Find the non-error metric
		// And, if there was an RPC error, also the error metric
		var entry *gocl.Metric
		var entryErr *gocl.Metric
		for _, e := range d.Metric {
			for _, l := range e.Label {
				if l.GetName() != "error" {
					continue
				}
				if l.GetValue() == "<nil>" {
					entry = e
				} else {
					entryErr = e
				}
			}
		}
		if entry == nil {
			entry = d.Metric[0]
		}
		labels := make(map[string]string)
		if entry != nil {
			for _, label := range entry.Label {
				labels[label.GetName()] = label.GetValue()
			}
		}
		labelsErr := make(map[string]string)
		if entryErr != nil {
			for _, label := range entryErr.Label {
				labelsErr[label.GetName()] = label.GetValue()
			}
		}
		require.Equal(t, "foobar", labels["rpc"])
		if strings.HasPrefix(name, "client_") {
			require.Equal(t, reqOut.Method, labels["method"])
		}

		switch name {
		case "server_params_size_total":
			require.EqualValues(t, 36, entry.Counter.GetValue())
			require.Equal(t, reqIn.Method, labels["method"])
		case "server_request_duration_seconds":
			require.NotZero(t, entry.Histogram.GetSampleSum())
			require.Equal(t, reqIn.Method, labels["method"])
		case "server_requests_total":
			require.EqualValues(t, 2, entry.Counter.GetValue())
			require.Equal(t, reqIn.Method, labels["method"])
		case "server_responses_total":
			require.EqualValues(t, 1, entry.Counter.GetValue())
			require.EqualValues(t, 1, entryErr.Counter.GetValue())
			require.Equal(t, reqIn.Method, labels["method"])
			require.Equal(t, "rpc_-123", labelsErr["error"])
		case "server_results_size_total":
			require.EqualValues(t, 6, entry.Counter.GetValue())
			require.Equal(t, reqIn.Method, labels["method"])
		case "client_params_size_total":
			require.EqualValues(t, 2*len(reqOut.Params), entry.Counter.GetValue())
		case "client_request_duration_seconds":
			require.NotZero(t, entry.Histogram.GetSampleSum())
		case "client_requests_total":
			require.EqualValues(t, 2, entry.Counter.GetValue())
		case "client_responses_total":
			require.EqualValues(t, 1, entry.Counter.GetValue())
			require.EqualValues(t, 1, entryErr.Counter.GetValue())
			require.Equal(t, "rpc_-42", labelsErr["error"])
		case "client_results_size_total":
			require.EqualValues(t, 6, entry.Counter.GetValue())
		default:
			t.Error("unrecognized rpc metric", name)
		}
	}
}
