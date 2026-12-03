package mixedel

import (
	"context"
	"testing"
	"time"

	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/dsl"
	"github.com/ethereum-optimism/optimism/op-devstack/presets"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/sources/batching/rpcblock"
	"github.com/ethereum-optimism/optimism/op-service/txinclude"
	"github.com/ethereum-optimism/optimism/op-service/txintent/bindings"
	"github.com/ethereum-optimism/optimism/op-service/txintent/contractio"
	"github.com/ethereum-optimism/optimism/op-service/txplan"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

func TestFailedETHDeposit(gt *testing.T) {
	t := devtest.SerialT(gt)
	sys := presets.NewMantleMixedEL(t)
	require := t.Require()
	sender := sys.FunderL1.NewFundedEOA(eth.OneTenthEther)
	tokenAddr := common.HexToAddress("0xdEAddEaDdeadDEadDEADDEAddEADDEAddead1111")
	token := bindings.NewBindings[bindings.OptimismMintableERC20](
		bindings.WithTest(t), bindings.WithClient(sys.L2EL.Escape().EthClient()), bindings.WithTo(tokenAddr))
	mint, transfer := eth.GWei(2_000_000), eth.GWei(1_000_000)
	// BVM_ETH.mint reverts for a contract call. The protocol mint and transfer
	// run before that call and must survive it in both the receipt and state.
	mintCall := token.Mint(sender.Address(), mint)
	data, err := mintCall.EncodeInput()
	require.NoError(err)
	portalAddr := sys.L2Chain.Escape().RollupConfig().DepositContractAddress
	portal := bindings.NewBindings[bindings.MantleOptimismPortal](
		bindings.WithTest(t), bindings.WithClient(sys.L1EL.EthClient()), bindings.WithTo(portalAddr))
	l1, err := contractio.Write(portal.DepositTransaction(transfer, eth.ZeroWei, tokenAddr, eth.ZeroWei, 300_000, false, data),
		t.Ctx(), sender.Plan(), txplan.WithValue(mint), txplan.WithGasRatio(2))
	require.NoError(err)
	require.Equal(types.ReceiptStatusSuccessful, l1.Status)
	deps, err := derive.UserDeposits([]*types.Receipt{l1}, portalAddr)
	require.NoError(err)
	require.Len(deps, 1)
	hash := types.NewTx(deps[0]).Hash()

	ctx, cancel := context.WithTimeout(t.Ctx(), 2*time.Minute)
	defer cancel()
	receipt, err := txinclude.NewMonitor(sys.L2EL.Escape().EthClient(), time.Second).TransactionReceipt(ctx, hash)
	require.NoError(err)
	height := receipt.BlockNumber.Uint64()
	require.Positive(height)
	checkSafeWindow(t, sys, height-1, height)
	block := sys.L2EL.BlockRefByNumber(height)
	require.Equal(receipt.BlockHash, block.Hash)

	mintData, transferData := mint.Bytes32(), transfer.Bytes32()
	senderTopic, receiverTopic := common.BytesToHash(sender.Address().Bytes()), common.BytesToHash(tokenAddr.Bytes())
	expected := []types.Log{
		{Address: tokenAddr, Topics: []common.Hash{crypto.Keccak256Hash([]byte("Mint(address,uint256)")), senderTopic}, Data: mintData[:]},
		{Address: tokenAddr, Topics: []common.Hash{crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)")), senderTopic, receiverTopic}, Data: transferData[:]},
	}
	for _, node := range []*dsl.L2ELNode{sys.L2EL, sys.L2ELB, sys.L2ELC} {
		client := node.Escape().EthClient()
		got, err := client.TransactionReceipt(t.Ctx(), hash)
		require.NoErrorf(err, "%s deposit %s", node, hash)
		require.Equalf(hash, got.TxHash, "%s deposit hash", node)
		require.Equalf(block.Hash, got.BlockHash, "%s deposit block", node)
		require.EqualValuesf(types.DepositTxType, got.Type, "%s receipt type", node)
		require.Equalf(types.ReceiptStatusFailed, got.Status, "%s deposit status", node)
		require.Lessf(got.GasUsed, deps[0].Gas, "%s contract must revert before exhausting the deposit gas", node)
		require.Lenf(got.Logs, len(expected), "%s deposit logs", node)
		for i, want := range expected {
			require.Equalf(want.Address, got.Logs[i].Address, "%s log[%d] address", node, i)
			require.Equalf(want.Topics, got.Logs[i].Topics, "%s log[%d] topics", node, i)
			require.Equalf(want.Data, got.Logs[i].Data, "%s log[%d] data", node, i)
		}

		erc20 := bindings.NewBindings[bindings.OptimismMintableERC20](
			bindings.WithTest(t), bindings.WithClient(client), bindings.WithTo(tokenAddr))
		balances := func(hash common.Hash) (eth.ETH, eth.ETH) {
			values, err := client.NewMultiCaller(2).Call(t.Ctx(), rpcblock.ByHash(hash),
				contractio.NewBatchableCall(erc20.BalanceOf(sender.Address())),
				contractio.NewBatchableCall(erc20.BalanceOf(tokenAddr)))
			require.NoErrorf(err, "%s balances at %s", node, hash)
			return values[0].Get(0).(eth.ETH), values[1].Get(0).(eth.ETH)
		}
		senderBefore, receiverBefore := balances(block.ParentHash)
		senderAfter, receiverAfter := balances(block.Hash)
		require.Equalf(senderBefore.Add(mint.Sub(transfer)), senderAfter, "%s sender BVM_ETH", node)
		require.Equalf(receiverBefore.Add(transfer), receiverAfter, "%s receiver BVM_ETH", node)
	}
}
