package helpers

import (
	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
)

// Temporary until the root go.mod switches to upstream go-ethereum.
type l1Execution struct {
	l1GasPool *core.GasPool
}

func (s *L1Miner) preExecution(t Testing, parent *types.Header) {
	header := s.l1BuildingHeader
	if header.SlotNumber != nil {
		t.Fatal("Amsterdam L1 block construction requires upstream geth")
	}
	if header.ParentBeaconRoot == nil {
		return
	}
	ctx := core.NewEVMBlockContext(header, s.l1Chain, nil, s.l1Cfg.Config, s.l1BuildingState)
	evm := vm.NewEVM(ctx, s.l1BuildingState, s.l1Cfg.Config, *s.l1Chain.GetVMConfig())
	core.ProcessBeaconBlockRoot(*header.ParentBeaconRoot, evm)
	if s.l1Cfg.Config.IsPrague(header.Number, header.Time) {
		core.ProcessParentBlockHash(parent.Hash(), evm)
	}
}

func (s *L1Miner) RemainingBlockGas() uint64 {
	return s.l1GasPool.Gas()
}

func (s *L1Miner) applyTransaction(_ Testing, tx *types.Transaction) (*types.Receipt, error) {
	header := s.l1BuildingHeader
	s.l1BuildingState.SetTxContext(tx.Hash(), len(s.L1Transactions))
	ctx := core.NewEVMBlockContext(header, s.l1Chain, nil, s.l1Cfg.Config, s.l1BuildingState)
	evm := vm.NewEVM(ctx, s.l1BuildingState, s.l1Cfg.Config, *s.l1Chain.GetVMConfig())
	return core.ApplyTransaction(evm, s.l1GasPool, s.l1BuildingState, header, tx)
}

func (s *L1Miner) assembleBlock(t Testing, body *types.Body, logs []*types.Log) *types.Block {
	header := s.l1BuildingHeader
	if s.l1Cfg.Config.IsPrague(header.Number, header.Time) {
		ctx := core.NewEVMBlockContext(header, s.l1Chain, nil, s.l1Cfg.Config, s.l1BuildingState)
		evm := vm.NewEVM(ctx, s.l1BuildingState, s.l1Cfg.Config, vm.Config{})
		requests := [][]byte{}
		require.NoError(t, core.ParseDepositLogs(&requests, logs, s.l1Cfg.Config))
		require.NoError(t, core.ProcessWithdrawalQueue(&requests, evm))
		require.NoError(t, core.ProcessConsolidationQueue(&requests, evm))
		hash := types.CalcRequestsHash(requests)
		header.RequestsHash = &hash
	}
	block, err := core.AssembleBlock(s.l1Chain.Engine(), s.l1Chain, header, s.l1BuildingState, body, s.l1Receipts)
	require.NoError(t, err, "assemble L1 block")
	return block
}

func (s *L1Miner) commitState() (common.Hash, error) {
	header := s.l1BuildingHeader
	return s.l1BuildingState.Commit(header.Number.Uint64(), s.l1Cfg.Config.IsEIP158(header.Number), s.l1Cfg.Config.IsCancun(header.Number, header.Time))
}

func CalldataIntrinsicGas(data []byte) (uint64, error) {
	cost, err := core.IntrinsicGas(data, nil, nil, false, true, true, false, false)
	return cost.Sum(), err
}
