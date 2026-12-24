package jsonrpc

import (
	"context"
	"testing"

	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"
)

type failingEngine struct{}

func (failingEngine) Seal() (string, error) {
	return "", &Error{Code: -38001, Message: "unknown payload", Data: "payload id"}
}

func TestRPCErrorRoundTrip(t *testing.T) {
	server := rpc.NewServer()
	defer server.Stop()
	require.NoError(t, server.RegisterName("engine", failingEngine{}))
	cl := rpc.DialInProc(server)
	defer cl.Close()
	err := cl.CallContext(context.Background(), nil, "engine_seal")
	var code rpc.Error
	require.ErrorAs(t, err, &code)
	require.Equal(t, -38001, code.ErrorCode())
	require.EqualError(t, err, "unknown payload")
	var data rpc.DataError
	require.ErrorAs(t, err, &data)
	require.Equal(t, "payload id", data.ErrorData())
	require.EqualError(t, &Error{Code: -38001}, "json-rpc error -38001")
}
