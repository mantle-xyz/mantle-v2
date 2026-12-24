package rpc

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ethereum/go-ethereum/rpc"

	"github.com/ethereum-optimism/optimism/op-service/jsonrpc"
)

// Keep untrusted method names out of Prometheus labels. Geth lowercases the
// first rune of exported method names when registering an RPC service.
func (b *Handler) trackMethods(api rpc.API) {
	typ := reflect.TypeOf(api.Service)
	for i := 0; i < typ.NumMethod(); i++ {
		method := typ.Method(i)
		if !method.IsExported() {
			continue
		}
		first, n := utf8.DecodeRuneInString(method.Name)
		b.methods.Store(api.Namespace+"_"+string(unicode.ToLower(first))+method.Name[n:], struct{}{})
	}
}

func (b *Handler) methodLabel(method string) string {
	if method == "health_status" || method == "rpc_modules" {
		return method
	}
	if _, ok := b.methods.Load(method); ok {
		return method
	}
	return "unknown"
}

// The RPC server limits reads of the body. Tee only what it actually reads,
// inside the authentication stack, so rejected requests are never pre-read.
func (b *Handler) recordHTTP(server *rpc.Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody {
			server.ServeHTTP(w, r)
			return
		}
		var request bytes.Buffer
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.TeeReader(r.Body, &request), r.Body}
		start := time.Now()
		server.ServeHTTP(&rpcResponseWriter{ResponseWriter: w, observe: func(response []byte) {
			b.recordExchange(request.Bytes(), response, time.Since(start))
		}}, r)
	})
}

// Geth writes the complete JSON-RPC response (including any batch) in one
// Write. Inspect the uncompressed frame in place, without retaining a second
// copy or changing how geth flushes error responses.
type rpcResponseWriter struct {
	http.ResponseWriter
	observe func([]byte)
}

func (w *rpcResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err == nil && n == len(p) {
		w.observe(p)
	}
	return n, err
}

func (w *rpcResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *rpcResponseWriter) Flush()                      { _ = http.NewResponseController(w.ResponseWriter).Flush() }

// Only the byte counts are needed, even for large payloads.
type jsonSize int

func (n *jsonSize) UnmarshalJSON(data []byte) error {
	*n = jsonSize(len(data))
	return nil
}

type rpcRequest struct {
	ID     json.RawMessage
	Method string
	Params jsonSize
}

type rpcResponse struct {
	ID     json.RawMessage
	Result jsonSize
	Error  *struct{ Code int }
}

func rpcMessages[T any](data []byte) []T {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil
	}
	if data[0] == '[' {
		var batch []T
		if json.Unmarshal(data, &batch) == nil {
			return batch
		}
	} else if data[0] == '{' {
		var msg T
		if json.Unmarshal(data, &msg) == nil {
			return []T{msg}
		}
	}
	return nil
}

func (b *Handler) recordExchange(request, response []byte, duration time.Duration) {
	responses := rpcMessages[rpcResponse](response)
	if len(responses) == 0 {
		return
	}
	// Notifications have no ID. Match by ID, since a batch can be reordered.
	calls := make(map[string]rpcRequest, len(responses))
	for _, req := range rpcMessages[rpcRequest](request) {
		if len(req.ID) == 0 || req.Method == "" {
			continue
		}
		id := string(req.ID)
		if _, duplicate := calls[id]; duplicate {
			// An ambiguous ID cannot be attributed to a particular method.
			calls[id] = rpcRequest{}
			continue
		}
		calls[id] = req
	}
	for _, resp := range responses {
		id := string(resp.ID)
		req, ok := calls[id]
		if !ok || req.Method == "" {
			continue
		}
		delete(calls, id)
		call := jsonrpc.ServerCall{
			Method:     b.methodLabel(req.Method),
			ParamsSize: int(req.Params),
			ResultSize: int(resp.Result),
			Duration:   duration,
		}
		if resp.Error != nil {
			call.ErrorCode = &resp.Error.Code
		}
		b.recorder.RecordIncoming(call)
	}
}
