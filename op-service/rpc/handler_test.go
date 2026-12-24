package rpc

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-service/apis"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
	"github.com/ethereum-optimism/optimism/op-service/txmgr"
	"github.com/ethereum/go-ethereum/log"
	gn "github.com/ethereum/go-ethereum/node"
	"github.com/ethereum/go-ethereum/rpc"
)

func TestHandler(t *testing.T) {
	logger := testlog.Logger(t, log.LevelInfo)
	h := NewHandler("v1.2.3", WithLogger(logger))
	t.Cleanup(h.Stop)

	rpcEntry := rpc.API{
		Namespace: "foo",
		Service:   new(testAPI),
	}

	require.ErrorContains(t, h.AddRPC("/"), "suffix")
	require.ErrorContains(t, h.AddRPC(""), "already exists")
	require.ErrorContains(t, h.AddAPIToRPC("/extra", rpcEntry), "not found")
	require.NoError(t, h.AddRPC("/extra"))
	require.NoError(t, h.AddAPIToRPC("/extra", rpcEntry))

	// WS-RPC / HTTP-RPC / health are tested in server_test.go
}

// Geth calls MarshalJSON directly on top-level RPC results, including typed
// nil pointers. json.Marshal alone would hide a nil-unsafe receiver.
func TestRPCNilPointerResults(t *testing.T) {
	for _, api := range []reflect.Type{
		reflect.TypeFor[apis.RollupNodeServer](),
		reflect.TypeFor[apis.OpnodeAdminServer](),
		reflect.TypeFor[apis.P2PClient](),
		reflect.TypeFor[apis.OPStackAPI](),
		reflect.TypeFor[apis.BatcherAdminServer](),
		reflect.TypeFor[apis.ProposerAdminServer](),
		reflect.TypeFor[*txmgr.SimpleTxmgrAPI](),
	} {
		for i := 0; i < api.NumMethod(); i++ {
			method := api.Method(i)
			if method.Type.NumOut() == 0 || method.Type.Out(0).Kind() != reflect.Pointer {
				continue
			}
			t.Run(api.String()+"/"+method.Name, func(t *testing.T) {
				result := reflect.Zero(method.Type.Out(0)).Interface()
				var data []byte
				var err error
				if m, ok := result.(json.Marshaler); ok {
					require.NotPanics(t, func() { data, err = m.MarshalJSON() })
				} else {
					data, err = json.Marshal(result)
				}
				require.NoError(t, err)
				require.JSONEq(t, "null", string(data))
			})
		}
	}
}

func TestHandlerAuthentication(t *testing.T) {
	logger := testlog.Logger(t, log.LevelInfo)

	// generate JWT Secret
	var jwtSecret eth.Bytes32
	_, err := io.ReadFull(rand.Reader, jwtSecret[:])
	require.NoError(t, err)

	server := ServerFromConfig(&ServerConfig{
		RpcOptions: []Option{
			WithLogger(logger),
			WithWebsocketEnabled(),
			WithJWTSecret(jwtSecret[:]),
		},
		Host:       "127.0.0.1",
		Port:       0,
		AppVersion: "test",
	})

	namespace := "test"
	server.AddAPI(rpc.API{
		Namespace: namespace,
		Service:   new(testAPI),
	})

	isAuthenticated := false
	require.NoError(t, server.Handler.AddRPCWithAuthentication("/public", &isAuthenticated))
	require.NoError(t, server.AddAPIToRPC("/public", rpc.API{
		Namespace: namespace,
		Service:   new(testAPI),
	}))
	require.NoError(t, server.Start(), "must start")

	t.Cleanup(func() {
		err := server.Stop()
		if err != nil {
			panic(err)
		}
	})

	endpoint := "http://" + server.Endpoint()
	publicClient, err := rpc.Dial(endpoint + "/public")
	require.NoError(t, err)
	t.Cleanup(publicClient.Close)

	defaultUnauthenticatedClient, err := rpc.Dial(endpoint)
	require.NoError(t, err)
	t.Cleanup(defaultUnauthenticatedClient.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	defaultAuthenticatedClient, err := client.NewRPC(ctx, logger, endpoint, client.WithGethRPCOptions(rpc.WithHTTPAuth(gn.NewJWTAuth(jwtSecret))))
	require.NoError(t, err)
	t.Cleanup(defaultAuthenticatedClient.Close)

	t.Run("public RPC", func(t *testing.T) {
		var res int
		require.NoError(t, publicClient.Call(&res, namespace+"_frobnicate", 2))
		require.Equal(t, 4, res)
	})

	t.Run("default RPC - unauthenticated", func(t *testing.T) {
		var res int
		require.ErrorContains(t, defaultUnauthenticatedClient.Call(&res, namespace+"_frobnicate", 2), "missing token")
	})

	t.Run("default RPC - authenticated", func(t *testing.T) {
		var res int
		require.NoError(t, defaultAuthenticatedClient.CallContext(ctx, &res, namespace+"_frobnicate", 6))
		require.Equal(t, 12, res)
	})
}

func TestHTTPHandlerStackCompatibility(t *testing.T) {
	const origin = "https://app.example.org"
	h := NewHandler("test", WithCORSHosts([]string{origin}), WithVHosts([]string{"node.example.org"}))
	t.Cleanup(h.Stop)
	call := func(host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"health_status"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, http.StatusForbidden, call("other.example.org").Code)
	w := call("node.example.org")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, origin, w.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, "gzip", w.Header().Get("Content-Encoding"))
	gz, err := gzip.NewReader(w.Body)
	require.NoError(t, err)
	body, err := io.ReadAll(gz)
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":"test"}`, string(body))
}
