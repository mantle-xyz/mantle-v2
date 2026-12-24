package sources

import (
	"context"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

type receiptBackend struct {
	hash   common.Hash
	result json.RawMessage
}

func (b receiptBackend) GetTransactionReceipt(hash common.Hash) json.RawMessage {
	if hash != b.hash {
		return nil
	}
	return b.result
}

func TestFetchMantleReceipt(t *testing.T) {
	block := eth.BlockID{Hash: common.Hash{1}, Number: 42}
	txHash := common.Hash{2}
	nonce := uint64(7)
	input := &optypes.Receipt{
		Receipt: types.Receipt{
			Type: optypes.DepositTxType, Status: 1, GasUsed: 21000, CumulativeGasUsed: 21000,
			BlockHash: block.Hash, BlockNumber: big.NewInt(42), TxHash: txHash, Logs: []*types.Log{},
		},
		DepositNonce: &nonce, TokenRatio: big.NewInt(4000),
	}
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	server := rpc.NewServer()
	defer server.Stop()
	require.NoError(t, server.RegisterName("eth", receiptBackend{txHash, raw}))
	client := rpc.DialInProc(server)
	defer client.Close()
	ctx := context.Background()
	_, err = FetchL2Receipt(ctx, client, common.Hash{})
	require.ErrorIs(t, err, ethereum.NotFound)
	got, err := FetchL2Receipt(ctx, client, txHash)
	require.NoError(t, err)
	require.Equal(t, input.DepositNonce, got.DepositNonce)
	require.Equal(t, input.TokenRatio, got.TokenRatio)
	root := common.HexToHash("0xd19338b387dee74026dee1dd0c1e74b9a6a167331616c37d44419f8a1081d833")
	receipts := types.Receipts{&got.Receipt}
	require.NoError(t, validateReceipts(block, root, []common.Hash{txHash}, receipts))
	got.Status = 0
	require.ErrorContains(t, validateReceipts(block, root, []common.Hash{txHash}, receipts), "expected receipt root")
}

type receiptBlockBackend struct {
	header   RPCHeader
	block    json.RawMessage
	receipts []*optypes.Receipt
}

func (b *receiptBlockBackend) GetBlockByNumber(_ string, full bool) json.RawMessage {
	if full {
		return b.block
	}
	header, _ := json.Marshal(b.header)
	return header
}

func (b *receiptBlockBackend) GetBlockByHash(hash common.Hash, full bool) json.RawMessage {
	if hash != b.header.Hash {
		return nil
	}
	return b.GetBlockByNumber("", full)
}

func (b *receiptBlockBackend) GetBlockReceipts(hash common.Hash) []*optypes.Receipt {
	if hash != b.header.Hash {
		return nil
	}
	return b.receipts
}

func (b *receiptBlockBackend) GetRawReceipts(hash common.Hash) ([]hexutil.Bytes, error) {
	var raw []hexutil.Bytes
	for _, r := range b.GetBlockReceipts(hash) {
		encoded, err := r.MarshalBinary()
		if err != nil {
			return nil, err
		}
		raw = append(raw, encoded)
	}
	return raw, nil
}

func TestMixedL2Receipts(t *testing.T) {
	deposit := &optypes.DepositTx{Gas: 21000, Value: big.NewInt(1), EthValue: big.NewInt(2), EthTxValue: big.NewInt(0)}
	user := types.NewTx(&types.DynamicFeeTx{Gas: 32000, Data: []byte("user")})
	first, err := deposit.MarshalBinary()
	require.NoError(t, err)
	second, err := user.MarshalBinary()
	require.NoError(t, err)
	nonce := uint64(7)
	scalar := uint64(1337)
	receipts := []*optypes.Receipt{
		{Receipt: types.Receipt{Type: optypes.DepositTxType, Status: 1, CumulativeGasUsed: 21000, GasUsed: 21000, TxHash: deposit.Hash(), Logs: []*types.Log{}}, DepositNonce: &nonce},
		{Receipt: types.Receipt{Type: user.Type(), Status: 1, CumulativeGasUsed: 53000, GasUsed: 32000, TransactionIndex: 1, TxHash: user.Hash(), Logs: []*types.Log{}}, TokenRatio: big.NewInt(4000), DAFootprintGasScalar: &scalar},
	}
	wr := common.Hash{1}
	h := RPCHeader{
		Number: 42, UncleHash: types.EmptyUncleHash, BaseFee: (*hexutil.Big)(big.NewInt(1)), WithdrawalsRoot: &wr,
		TxHash:      types.DeriveSha(RawTransactions{first, second}, trie.NewStackTrie(nil)),
		ReceiptHash: types.DeriveSha(optypes.ReceiptTrie{&receipts[0].Receipt, &receipts[1].Receipt}, trie.NewStackTrie(nil)),
	}
	h.Hash = h.computeBlockHash()
	for _, r := range receipts {
		r.BlockNumber = big.NewInt(42)
		r.BlockHash = h.Hash
	}
	block, err := json.Marshal(struct {
		RPCHeader
		Transactions []any             `json:"transactions"`
		Withdrawals  types.Withdrawals `json:"withdrawals"`
	}{h, []any{deposit, user}, types.Withdrawals{}})
	require.NoError(t, err)
	server := rpc.NewServer()
	defer server.Stop()
	backend := &receiptBlockBackend{h, block, receipts}
	require.NoError(t, server.RegisterName("eth", backend))
	require.NoError(t, server.RegisterName("debug", backend))

	raw, err := backend.GetRawReceipts(h.Hash)
	require.NoError(t, err)
	hashes := []common.Hash{deposit.Hash(), user.Hash()}
	decoded, err := eth.DecodeRawL2Receipts(h.BlockID(), raw, hashes)
	require.NoError(t, err)
	require.Equal(t, &nonce, decoded[0].DepositNonce)
	require.Nil(t, decoded[1].DepositNonce)
	_, err = eth.DecodeRawL2Receipts(h.BlockID(), raw, hashes[:1])
	require.ErrorContains(t, err, "expected 1")

	open := func(t *testing.T, kind RPCProviderKind) *L2Client {
		cfg := L2ClientSimpleConfig(&rollup.Config{}, false, 10, 10)
		cfg.RPCProviderKind = kind
		cl, err := NewL2Client(client.NewBaseRPCClient(rpc.DialInProc(server)), log.New(), nil, cfg)
		require.NoError(t, err)
		t.Cleanup(cl.Close)
		return cl
	}
	ctx := context.Background()
	for _, kind := range []RPCProviderKind{RPCKindStandard, RPCKindDebugGeth} {
		t.Run(kind.String(), func(t *testing.T) {
			cl := open(t, kind)
			// All views share the same cached body. Filtering a view must not
			// change the transaction order used to fetch and verify receipts.
			payload, err := cl.PayloadByNumber(ctx, 42)
			require.NoError(t, err)
			require.Equal(t, []hexutil.Bytes{first, second}, payload.ExecutionPayload.Transactions)
			_, _, err = cl.InfoAndTxsByHash(ctx, h.Hash)
			require.ErrorIs(t, err, ErrOpTxInBody)
			_, users, err := cl.InfoAndUserTxsByHash(ctx, h.Hash)
			require.NoError(t, err)
			require.Len(t, users, 1)
			require.Equal(t, user.Hash(), users[0].Hash())
			_, deposits, err := cl.InfoAndDepositsByHash(ctx, h.Hash)
			require.NoError(t, err)
			require.Len(t, deposits, 1)
			require.Equal(t, deposit.Hash(), deposits[0].Hash())
			_, firstDeposit, err := cl.InfoAndFirstDepositByHash(ctx, h.Hash)
			require.NoError(t, err)
			require.Equal(t, deposits[0], firstDeposit)
			_, _, err = cl.InfoAndTxsByNumber(ctx, 42)
			require.ErrorIs(t, err, ErrOpTxInBody)
			_, usersByNumber, err := cl.InfoAndUserTxsByNumber(ctx, 42)
			require.NoError(t, err)
			require.Len(t, usersByNumber, 1)
			require.Equal(t, user.Hash(), usersByNumber[0].Hash())
			info, rs, err := cl.FetchReceiptsByNumber(ctx, 42)
			require.NoError(t, err)
			require.Equal(t, h.Hash, info.Hash())
			require.Len(t, rs, 2)
			require.Equal(t, deposit.Hash(), rs[0].TxHash)
			require.Equal(t, user.Hash(), rs[1].TxHash)
			require.Equal(t, uint64(32000), rs[1].GasUsed)
			_, again, err := cl.FetchReceipts(ctx, h.Hash)
			require.NoError(t, err)
			require.Equal(t, rs, again)
		})
	}
	cl := open(t, RPCKindStandard)
	env, err := cl.PayloadByHash(ctx, h.Hash)
	require.NoError(t, err)
	extended, err := FetchL2BlockReceipts(ctx, cl.RPC(), env.ExecutionPayload)
	require.NoError(t, err)
	require.Len(t, extended, 2)
	require.Equal(t, &nonce, extended[0].DepositNonce)
	require.Equal(t, &scalar, extended[1].DAFootprintGasScalar)
	require.Equal(t, big.NewInt(4000), extended[1].TokenRatio)
	receipts[0].TxHash = user.Hash()
	_, err = FetchL2BlockReceipts(ctx, cl.RPC(), env.ExecutionPayload)
	require.ErrorContains(t, err, "unexpected tx hash")
	_, _, err = cl.FetchReceipts(ctx, h.Hash)
	require.ErrorContains(t, err, "unexpected tx hash")
	receipts[0].TxHash = deposit.Hash()
	receipts[0].Status = 0
	_, err = FetchL2BlockReceipts(ctx, cl.RPC(), env.ExecutionPayload)
	require.ErrorContains(t, err, "expected receipt root")
	_, _, err = cl.FetchReceipts(ctx, h.Hash)
	require.ErrorContains(t, err, "expected receipt root")
}
