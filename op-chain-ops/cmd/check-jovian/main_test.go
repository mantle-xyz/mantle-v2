package main

import (
	"encoding/binary"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-core/predeploys"
	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/sources"
)

type testRPC struct{ block *sources.RPCBlock }

func (r testRPC) GetBlockByNumber(label string, full bool) (*sources.RPCBlock, error) {
	if label != "latest" || !full {
		return nil, fmt.Errorf("expected full latest block")
	}
	return r.block, nil
}

func TestCheckBlockReadsDepositAndUserTx(t *testing.T) {
	data := make([]byte, 178)
	binary.BigEndian.PutUint32(data, 0x49e72383)
	binary.BigEndian.PutUint16(data[176:], 400)
	deposit, err := (&optypes.DepositTx{Data: data}).MarshalBinary()
	require.NoError(t, err)
	tx, err := types.NewTx(&types.LegacyTx{Gas: 21000}).MarshalBinary()
	require.NoError(t, err)
	block := &sources.RPCBlock{Transactions: sources.RawTransactions{deposit, tx}}
	block.Number = 100
	block.UncleHash = types.EmptyUncleHash
	block.BaseFee = (*hexutil.Big)(big.NewInt(1))
	block.WithdrawalsRoot = &types.EmptyWithdrawalsHash
	block.Withdrawals = &types.Withdrawals{}
	block.ExcessBlobGas = new(hexutil.Uint64)
	block.TxHash = types.DeriveSha(block.Transactions, trie.NewStackTrie(nil))
	for _, size := range []hexutil.Uint64{40000, 39999} {
		block.BlobGasUsed = &size
		block.Hash = block.CreateGethHeader().Hash()
		server := rpc.NewServer()
		defer server.Stop()
		require.NoError(t, server.RegisterName("eth", testRPC{block}))
		rpcClient := rpc.DialInProc(server)
		defer rpcClient.Close()
		logger := log.New()
		source, err := sources.NewEthClient(client.NewBaseRPCClient(rpcClient), logger, nil, sources.DefaultEthClientConfig(1))
		require.NoError(t, err)
		err = checkBlock(t.Context(), &actionEnv{log: logger, l2Source: source})
		if size == 40000 {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "expected DA footprint 40000")
		}
	}
}

func TestCheckBlockDepositOnly(t *testing.T) {
	data := make([]byte, 260)
	binary.BigEndian.PutUint32(data, 0x015d8eb9)
	tx, err := (&optypes.DepositTx{Data: data}).MarshalBinary()
	require.NoError(t, err)
	p := &eth.ExecutionPayload{Transactions: []eth.Data{tx}}
	require.ErrorContains(t, verifyFootprint(log.New(), p), "nil BlobGasUsed")
	p.BlobGasUsed = new(eth.Uint64Quantity)
	require.NoError(t, verifyFootprint(log.New(), p))
	*p.BlobGasUsed = 1
	require.ErrorContains(t, verifyFootprint(log.New(), p), "expected DA footprint 0")
}

type contractsRPC struct{ arsia bool }

func (r contractsRPC) Call(msg struct {
	To    common.Address
	Input hexutil.Bytes
}, label string) (hexutil.Bytes, error) {
	if label != "latest" {
		return nil, fmt.Errorf("unexpected block %s", label)
	}
	var value uint64
	switch {
	case msg.To == predeploys.GasPriceOracleAddr && msg.Input.String() == "0x1e2b6e7b": // isArsia()
		if r.arsia {
			value = 1
		}
	case msg.To == predeploys.L1BlockAddr && msg.Input.String() == "0xfe3d5710": // daFootprintGasScalar()
		value = 400
	default:
		return nil, fmt.Errorf("unexpected call to %s with data %s", msg.To, msg.Input)
	}
	return common.LeftPadBytes(new(big.Int).SetUint64(value).Bytes(), 32), nil
}

func TestMantleContractChecks(t *testing.T) {
	for _, active := range []bool{false, true} {
		server := rpc.NewServer()
		defer server.Stop()
		require.NoError(t, server.RegisterName("eth", contractsRPC{active}))
		el := ethclient.NewClient(rpc.DialInProc(server))
		defer el.Close()
		env := &actionEnv{log: log.New(), l2: el}
		err := checkGPO(t.Context(), env)
		if !active {
			require.ErrorContains(t, err, "not set to Arsia")
			continue
		}
		require.NoError(t, err)
		require.NoError(t, checkL1Block(t.Context(), env))
	}
}
