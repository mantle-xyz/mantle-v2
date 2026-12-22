package sources

import (
	"context"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
)

type payloadReader struct {
	rpcClient
	response []byte
}

func (r payloadReader) CallContext(_ context.Context, result any, _ string, _ ...any) error {
	return json.Unmarshal(r.response, result)
}

func TestMixedPayload(t *testing.T) {
	dep := &optypes.DepositTx{Value: big.NewInt(1), Gas: 21000, EthValue: big.NewInt(2), EthTxValue: big.NewInt(3)}
	tx := types.NewTx(&types.DynamicFeeTx{Gas: 32000, Data: []byte("hello")})
	first, err := dep.MarshalBinary()
	require.NoError(t, err)
	second, err := tx.MarshalBinary()
	require.NoError(t, err)
	want := RawTransactions{first, second}
	root := common.Hash{1}
	header := RPCHeader{
		Number: 42, UncleHash: types.EmptyUncleHash, BaseFee: (*hexutil.Big)(big.NewInt(1)),
		TxHash: types.DeriveSha(want, trie.NewStackTrie(nil)), WithdrawalsRoot: &root,
	}
	header.Hash = header.computeBlockHash()
	raw, err := json.Marshal(struct {
		RPCHeader
		Transactions []any             `json:"transactions"`
		Withdrawals  types.Withdrawals `json:"withdrawals"`
	}{header, []any{dep, tx}, types.Withdrawals{}})
	require.NoError(t, err)
	reader := payloadReader{response: raw}
	got, err := FetchL2Payload(context.Background(), reader, 42)
	require.NoError(t, err)
	require.Equal(t, []hexutil.Bytes(want), got.Transactions)
	_, err = FetchL2Payload(context.Background(), reader, 41)
	require.ErrorContains(t, err, "expected block number 41")
	var block RPCPayload
	require.NoError(t, json.Unmarshal(raw, &block))
	envelope, err := block.ExecutionPayloadEnvelope(false)
	require.NoError(t, err)
	require.Equal(t, []hexutil.Bytes(want), envelope.ExecutionPayload.Transactions)
	require.Equal(t, &root, envelope.ExecutionPayload.WithdrawalsRoot)

	block.Transactions[1], block.Transactions[0] = block.Transactions[0], block.Transactions[1]
	_, err = block.ExecutionPayloadEnvelope(false)
	require.ErrorContains(t, err, "transactions list")
	block.Transactions = want
	block.Withdrawals = nil
	_, err = block.ExecutionPayloadEnvelope(false)
	require.ErrorContains(t, err, "expected empty withdrawals")
	block.Hash = common.Hash{}
	_, err = block.ExecutionPayloadEnvelope(false)
	require.ErrorContains(t, err, "block hash")
}

func TestMalformedRPCTransactions(t *testing.T) {
	for _, obj := range []string{"null", `"0x1234"`, `{"type":"0x7e"}`, `{"type":"0x2"}`, `{"type":"0x7f"}`, `{"type":"0x17e"}`} {
		var txs RawTransactions
		err := json.Unmarshal([]byte("["+obj+"]"), &txs)
		require.ErrorContains(t, err, "transaction 0")
		require.Nil(t, txs)
	}
}
