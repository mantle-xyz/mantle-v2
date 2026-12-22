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
	require.Equal(t, []hexutil.Bytes{first, second}, got.Transactions)
	_, err = FetchL2Payload(context.Background(), reader, 41)
	require.ErrorContains(t, err, "expected block number 41")
	var block RPCBlock
	require.NoError(t, json.Unmarshal(raw, &block))
	encoded, err := json.Marshal(block.Transactions)
	require.NoError(t, err)
	var roundTrip RawTransactions
	require.NoError(t, json.Unmarshal(encoded, &roundTrip))
	require.Equal(t, want, roundTrip)
	require.Equal(t, []common.Hash{dep.Hash(), tx.Hash()}, roundTrip.Hashes())

	envelope, err := block.ExecutionPayloadEnvelope(false)
	require.NoError(t, err)
	require.Equal(t, []hexutil.Bytes{first, second}, envelope.ExecutionPayload.Transactions)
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

// TestL2PayloadWithdrawals checks the RPC shapes before withdrawals, with an
// empty list, and with the message passer root from Skadi or OP Isthmus.
func TestL2PayloadWithdrawals(t *testing.T) {
	deposit, err := (&optypes.DepositTx{Gas: 21000}).MarshalBinary()
	require.NoError(t, err)
	txs := RawTransactions{deposit}
	root := common.Hash{1}
	for _, tc := range []struct {
		name                    string
		withdrawals             *types.Withdrawals
		headerRoot, payloadRoot *common.Hash
	}{
		{"pre-withdrawals", nil, nil, nil},
		{"empty list", &types.Withdrawals{}, &types.EmptyWithdrawalsHash, nil},
		{"message passer", &types.Withdrawals{}, &root, &root},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := RPCBlock{
				RPCHeader: RPCHeader{
					Number: 1, UncleHash: types.EmptyUncleHash, BaseFee: (*hexutil.Big)(big.NewInt(1)),
					TxHash: types.DeriveSha(txs, trie.NewStackTrie(nil)), WithdrawalsRoot: tc.headerRoot,
				},
				Transactions: txs, Withdrawals: tc.withdrawals,
			}
			if tc.payloadRoot != nil {
				block.RequestsHash = &types.EmptyRequestsHash
			}
			block.Hash = block.computeBlockHash()
			env, err := block.ExecutionPayloadEnvelope(false)
			require.NoError(t, err)
			require.Equal(t, tc.withdrawals, env.ExecutionPayload.Withdrawals)
			require.Equal(t, tc.payloadRoot, env.ExecutionPayload.WithdrawalsRoot)
			hash, ok := env.CheckBlockHash()
			require.Equal(t, block.Hash, hash)
			require.True(t, ok)
		})
	}
}

func TestMalformedRPCTransactions(t *testing.T) {
	for _, obj := range []string{`"0x1234"`, `{"type":"0x7e"}`, `{"type":"0x2"}`, `{"type":"0x7f"}`, `{"type":"0x17e"}`} {
		var tx RawTransaction
		require.Error(t, json.Unmarshal([]byte(obj), &tx), obj)
		require.Nil(t, tx)
	}
	var invalid RawTransaction
	require.ErrorIs(t, json.Unmarshal([]byte(`{"type":"0x102"}`), &invalid), types.ErrTxTypeNotSupported)
	var block RPCBlock
	require.NoError(t, json.Unmarshal([]byte(`{"transactions":[null]}`), &block))
	block.UncleHash, block.BaseFee = types.EmptyUncleHash, (*hexutil.Big)(big.NewInt(1))
	block.Hash = block.computeBlockHash()
	for _, trust := range []bool{false, true} {
		_, _, err := block.Info(trust, false)
		require.ErrorContains(t, err, "block tx 0 is nil")
		_, err = block.ExecutionPayloadEnvelope(trust)
		require.ErrorContains(t, err, "block tx 0 is nil")
	}
}

func TestL1TransactionAccess(t *testing.T) {
	// An OP transaction anywhere in the block must fail a whole-body L1 read.
	tx := types.NewTx(&types.LegacyTx{Gas: 21000, GasPrice: big.NewInt(1)})
	raw := mustRawTransactions(types.Transactions{tx})
	txs, err := raw.Geth()
	require.NoError(t, err)
	require.Equal(t, tx.Hash(), txs[0].Hash())
	_, err = raw.FirstDeposit()
	require.ErrorIs(t, err, ErrMissingFirstDeposit)
	_, err = RawTransactions{}.FirstDeposit()
	require.ErrorIs(t, err, ErrMissingFirstDeposit)

	deposit, err := (&optypes.DepositTx{Value: big.NewInt(1), EthValue: big.NewInt(2)}).MarshalBinary()
	require.NoError(t, err)
	mixed := append(raw, deposit)
	_, err = mixed.Geth()
	require.ErrorIs(t, err, ErrOpTxInBody)
	_, err = mixed.FirstDeposit()
	require.ErrorIs(t, err, ErrMissingFirstDeposit)
}
