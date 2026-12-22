package sources

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-service/client"
)

type signalBackend struct{ received chan json.RawMessage }

func (b signalBackend) SignalSuperchainV1(msg json.RawMessage) string {
	b.received <- msg
	return "0x0000000000000000000000000000000000000009000000000000000000000000"
}

func TestSignalSuperchainV1(t *testing.T) {
	srv := rpc.NewServer()
	defer srv.Stop()
	backend := signalBackend{make(chan json.RawMessage, 1)}
	require.NoError(t, srv.RegisterName("engine", backend))
	cl := client.NewBaseRPCClient(rpc.DialInProc(srv))
	defer cl.Close()
	engine := NewEngineAPIClient(cl, log.New(), nil)
	got, err := engine.SignalSuperchainV1(context.Background(), opparams.ProtocolVersionV0{Major: 10}.Encode(), opparams.OPStackSupport)
	require.NoError(t, err)
	require.Equal(t, opparams.OPStackSupport, got)
	require.JSONEq(t, `{
 "recommended":"0x000000000000000000000000000000000000000a000000000000000000000000",
 "required":"0x0000000000000000000000000000000000000009000000000000000000000000"
 }`, string(<-backend.received))
}
