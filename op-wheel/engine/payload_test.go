package engine

import (
	"context"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/sources"
)

type payloadRPC struct {
	client.RPC
	call func(result any, method string, args ...any) error
}

func (c payloadRPC) CallContext(_ context.Context, result any, method string, args ...any) error {
	return c.call(result, method, args...)
}

func TestStatusAndCopyPayload(t *testing.T) {
	ctx := context.Background()
	deposit := &optypes.DepositTx{Gas: 21000, Value: big.NewInt(2), EthTxValue: big.NewInt(0)}
	raw, err := deposit.MarshalBinary()
	require.NoError(t, err)
	root, beacon := common.Hash{1}, common.Hash{2}
	zero := hexutil.Uint64(0)
	header := sources.RPCHeader{
		UncleHash: types.EmptyUncleHash, Number: 123, Time: 10,
		BaseFee: (*hexutil.Big)(big.NewInt(99)), GasUsed: 21000,
		TxHash:          types.DeriveSha(sources.RawTransactions{raw}, trie.NewStackTrie(nil)),
		WithdrawalsRoot: &root, ParentBeaconRoot: &beacon, BlobGasUsed: &zero, ExcessBlobGas: &zero,
	}
	header.Hash = header.CreateGethHeader().Hash()
	response, err := json.Marshal(struct {
		sources.RPCHeader
		Transactions []*optypes.DepositTx `json:"transactions"`
		Withdrawals  types.Withdrawals    `json:"withdrawals"`
	}{header, []*optypes.DepositTx{deposit}, types.Withdrawals{}})
	require.NoError(t, err)
	source := payloadRPC{call: func(result any, method string, args ...any) error {
		require.Equal(t, "eth_getBlockByNumber", method)
		if args[1].(bool) {
			return json.Unmarshal(response, result)
		}
		*result.(**types.Header) = header.CreateGethHeader()
		return nil
	}}
	status, err := Status(ctx, source)
	require.NoError(t, err)
	require.Equal(t, header.Hash, status.Head.Hash)
	require.Equal(t, uint64(1), status.Txs)
	require.Equal(t, big.NewInt(99), status.BaseFee)
	var calls int
	target := payloadRPC{call: func(result any, method string, args ...any) error {
		calls++
		require.Equal(t, string(eth.NewPayloadV4), method)
		require.Len(t, args, 4)
		payload := args[0].(*eth.ExecutionPayload)
		require.Equal(t, []eth.Data{raw}, payload.Transactions)
		require.Equal(t, &root, payload.WithdrawalsRoot)
		require.Equal(t, &beacon, args[2])
		result.(*eth.PayloadStatusV1).Status = eth.ExecutionValid
		return nil
	}}
	skadi := uint64(10)
	engine := sources.NewEngineAPIClient(target, log.New(), &rollup.Config{MantleSkadiTime: &skadi})
	require.NoError(t, CopyPayload(ctx, 123, source, engine))
	require.ErrorContains(t, CopyPayload(ctx, 124, source, engine), "expected block 124")
	require.Equal(t, 1, calls)
}
