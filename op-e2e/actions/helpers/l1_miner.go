package helpers

import (
	"fmt"
	"math/big"

	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/consensus/misc/eip1559"
	"github.com/ethereum/go-ethereum/consensus/misc/eip4844"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/types/bal"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/triedb"

	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/blobstore"
	"github.com/ethereum-optimism/optimism/op-service/bigs"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

// L1SlotTime is the simulated beacon slot length in seconds for action tests.
const L1SlotTime = 12

// L1Miner wraps a L1Replica with instrumented block building ability.
type L1Miner struct {
	L1Replica

	blobStore *blobstore.Store

	// L1 block building preferences
	prefCoinbase common.Address

	// L1 block building data
	l1GasPool        *core.GasPool
	l1AccessList     *bal.ConstructionBlockAccessList
	l1BuildingHeader *types.Header             // block header that we add txs to for block building
	l1BuildingState  *state.StateDB            // state used for block building
	pendingIndices   map[common.Address]uint64 // per account, how many txs from the pool were already included in the block, since the pool is lagging behind block mining.
	L1Transactions   []*types.Transaction      // collects txs that were successfully included into current block build
	l1Receipts       []*types.Receipt          // collect receipts of ongoing building
	l1Building       bool
	l1TxFailed       []*types.Transaction // log of failed transactions which could not be included
	// sidecars that come with the transactions
	l1BuildingBlobSidecars []*types.BlobTxSidecar
}

// NewL1Miner creates a new L1Replica that can also build blocks.
func NewL1Miner(t Testing, log log.Logger, genesis *core.Genesis) *L1Miner {
	rep := NewL1Replica(t, log, genesis)
	return &L1Miner{
		L1Replica: *rep,
		blobStore: blobstore.New(),
	}
}

func (s *L1Miner) BlobStore() *blobstore.Store {
	return s.blobStore
}

// ActL1StartBlock returns an action to build a new L1 block on top of the head block,
// with timeDelta added to the head block time.
func (s *L1Miner) ActL1StartBlock(timeDelta uint64) Action {
	return func(t Testing) {
		if s.l1Building {
			t.InvalidAction("not valid if we already started building a block")
		}
		if timeDelta == 0 {
			t.Fatalf("invalid time delta: %d", timeDelta)
		}

		parent := s.l1Chain.CurrentHeader()
		parentHash := parent.Hash()
		statedb, err := state.New(parent.Root, state.NewDatabase(triedb.NewDatabase(s.l1Database, nil), nil))
		if err != nil {
			t.Fatalf("failed to init state db around block %s (state %s): %v", parentHash, parent.Root, err)
		}
		header := &types.Header{
			ParentHash: parentHash,
			Coinbase:   s.prefCoinbase,
			Difficulty: common.Big0,
			Number:     new(big.Int).Add(parent.Number, common.Big1),
			GasLimit:   parent.GasLimit,
			Time:       parent.Time + timeDelta,
			Extra:      []byte("L1 was here"),
			MixDigest:  common.Hash{}, // TODO: maybe randomize this (prev-randao value)
		}

		if s.l1Cfg.Config.IsLondon(header.Number) {
			header.BaseFee = eip1559.CalcBaseFee(s.l1Cfg.Config, parent)
			// At the transition, double the gas limit so the gas target is equal to the old gas limit.
			if !s.l1Cfg.Config.IsLondon(parent.Number) {
				header.GasLimit = parent.GasLimit * s.l1Cfg.Config.ElasticityMultiplier()
			}
		}

		if s.l1Cfg.Config.IsShanghai(header.Number, header.Time) {
			header.WithdrawalsHash = &types.EmptyWithdrawalsHash
		}

		if s.l1Cfg.Config.IsCancun(header.Number, header.Time) {
			header.BlobGasUsed = new(uint64)
			excessBlobGas := eip4844.CalcExcessBlobGas(s.l1Cfg.Config, parent, header.Time)
			header.ExcessBlobGas = &excessBlobGas
			root := crypto.Keccak256Hash([]byte("fake-beacon-block-root"), header.Number.Bytes())
			header.ParentBeaconRoot = &root
		}
		if s.l1Cfg.Config.IsAmsterdam(header.Number, header.Time) {
			slot := (header.Time - s.l1Cfg.Timestamp) / L1SlotTime
			header.SlotNumber = &slot
		}

		s.l1Building = true
		s.l1BuildingHeader = header
		s.l1BuildingState = statedb
		s.l1Receipts = make([]*types.Receipt, 0)
		s.L1Transactions = make([]*types.Transaction, 0)
		s.pendingIndices = make(map[common.Address]uint64)
		s.l1BuildingBlobSidecars = make([]*types.BlobTxSidecar, 0)

		s.l1GasPool = core.NewGasPool(header.GasLimit)
		s.preExecution(t, parent)
	}
}

// ActL1IncludeTx includes the next tx from L1 tx pool from the given account
func (s *L1Miner) ActL1IncludeTx(from common.Address) Action {
	return func(t Testing) {
		if !s.l1Building {
			t.InvalidAction("no tx inclusion when not building l1 block")
			return
		}
		require.NoError(t, s.Eth.TxPool().Sync(), "must sync tx-pool to get accurate pending txs")
		getPendingIndex := func(from common.Address) uint64 {
			return s.pendingIndices[from]
		}
		cl := s.EthClient()
		defer cl.Close()
		tx := firstValidTx(t, from, getPendingIndex, s.Eth.TxPool().ContentFrom, cl.NonceAt)
		s.IncludeTx(t, tx)
		s.pendingIndices[from] = s.pendingIndices[from] + 1 // won't retry the tx
	}
}

// ActL1IncludeTxByHash tries to include a tx by tx-hash.
func (s *L1Miner) ActL1IncludeTxByHash(txHash common.Hash) Action {
	return func(t Testing) {
		if !s.l1Building {
			t.InvalidAction("no tx inclusion when not building l1 block")
			return
		}
		tx := s.Eth.TxPool().Get(txHash)
		require.NotNil(t, tx, "cannot find tx %s", txHash)
		s.IncludeTx(t, tx)
		from, err := s.l1Signer.Sender(tx)
		require.NoError(t, err)
		s.pendingIndices[from] = s.pendingIndices[from] + 1 // won't retry the tx
	}
}

func (s *L1Miner) IncludeTx(t Testing, tx *types.Transaction) *types.Receipt {
	from, err := s.l1Signer.Sender(tx)
	require.NoError(t, err)
	s.log.Info("including tx", "nonce", tx.Nonce(), "from", from, "to", tx.To())
	if tx.Gas() > s.l1BuildingHeader.GasLimit {
		t.Fatalf("tx consumes %d gas, more than available in L1 block %d", tx.Gas(), s.l1BuildingHeader.GasLimit)
	}
	if available := s.RemainingBlockGas(); tx.Gas() > available {
		t.InvalidAction("action takes too much gas: %d, only have %d", tx.Gas(), available)
		return nil
	}
	bare := tx.WithoutBlobTxSidecar()
	receipt, err := s.applyTransaction(t, bare)
	if err != nil {
		s.l1TxFailed = append(s.l1TxFailed, tx)
		t.Fatalf("failed to apply transaction to L1 block (tx %d): %v", len(s.L1Transactions), err)
	}
	s.l1Receipts = append(s.l1Receipts, receipt)
	s.L1Transactions = append(s.L1Transactions, bare)
	if tx.Type() == types.BlobTxType {
		require.True(t, s.l1Cfg.Config.IsCancun(s.l1BuildingHeader.Number, s.l1BuildingHeader.Time), "L1 must be cancun to process blob tx")
		sidecar := tx.BlobTxSidecar()
		require.NotNil(t, sidecar, "missing sidecar in blob transaction")
		hashes := tx.BlobHashes()
		require.Greater(t, len(hashes), 0, "blobless blob transaction")
		require.NoError(t, sidecar.ValidateBlobCommitmentHashes(hashes))
		if s.l1Cfg.Config.IsOsaka(s.l1BuildingHeader.Number, s.l1BuildingHeader.Time) {
			require.NoError(t, validateBlobSidecarOsaka(sidecar, hashes))
		} else {
			require.NoError(t, validateBlobSidecarLegacy(sidecar, hashes))
		}
		s.l1BuildingBlobSidecars = append(s.l1BuildingBlobSidecars, sidecar)
		*s.l1BuildingHeader.BlobGasUsed += receipt.BlobGasUsed
	}
	return receipt
}

// validateBlobSidecarLegacy implements pre-Osaka sidecar validation.
// Copied and adapted from op-geth core/txpool/validation.go
func validateBlobSidecarLegacy(sidecar *types.BlobTxSidecar, hashes []common.Hash) error {
	if sidecar.Version != types.BlobSidecarVersion0 {
		return fmt.Errorf("invalid sidecar version pre-osaka: %v", sidecar.Version)
	}
	if len(sidecar.Proofs) != len(hashes) {
		return fmt.Errorf("invalid number of %d blob proofs expected %d", len(sidecar.Proofs), len(hashes))
	}
	for i := range sidecar.Blobs {
		if err := kzg4844.VerifyBlobProof(&sidecar.Blobs[i], sidecar.Commitments[i], sidecar.Proofs[i]); err != nil {
			return fmt.Errorf("invalid blob %d: %w", i, err)
		}
	}
	return nil
}

// validateBlobSidecarOsaka implements Osaka sidecar validation.
// Copied and adapted from op-geth core/txpool/validation.go
func validateBlobSidecarOsaka(sidecar *types.BlobTxSidecar, hashes []common.Hash) error {
	if sidecar.Version != types.BlobSidecarVersion1 {
		return fmt.Errorf("invalid sidecar version post-osaka: %v", sidecar.Version)
	}
	if len(sidecar.Proofs) != len(hashes)*kzg4844.CellProofsPerBlob {
		return fmt.Errorf("invalid number of %d blob proofs expected %d", len(sidecar.Proofs), len(hashes)*kzg4844.CellProofsPerBlob)
	}
	return kzg4844.VerifyCellProofs(sidecar.Blobs, sidecar.Commitments, sidecar.Proofs)
}

func (s *L1Miner) ActL1SetFeeRecipient(coinbase common.Address) {
	s.prefCoinbase = coinbase
	if s.l1Building {
		s.l1BuildingHeader.Coinbase = coinbase
	}
}

// ActL1EndBlock finishes the new L1 block, and applies it to the chain as unsafe block
func (s *L1Miner) ActL1EndBlock(t Testing) *types.Block {
	t.Helper()
	if !s.l1Building {
		t.InvalidAction("cannot end L1 block when not building block")
		return nil
	}

	s.l1Building = false
	header := s.l1BuildingHeader
	header.GasUsed = s.l1GasPool.Used()
	body := &types.Body{Transactions: s.L1Transactions}
	if s.l1Cfg.Config.IsShanghai(header.Number, header.Time) {
		body.Withdrawals = types.Withdrawals{}
	}
	var logs []*types.Log
	for _, receipt := range s.l1Receipts {
		logs = append(logs, receipt.Logs...)
	}
	block := s.assembleBlock(t, body, logs)
	root, err := s.commitState()
	require.NoError(t, err, "commit L1 state")
	require.Equal(t, block.Root(), root, "no unexpected change in state-root")
	require.NoError(t, s.l1BuildingState.Database().TrieDB().Commit(root, false), "write L1 trie")

	_, err = s.l1Chain.InsertChain(types.Blocks{block})
	require.NoError(t, err, "insert L1 block")
	// Derivation indexes blobs across the entire block, including duplicates.
	globalBlobIndex := uint64(0)
	for _, sidecar := range s.l1BuildingBlobSidecars {
		for i, h := range sidecar.BlobHashes() {
			blob := (*eth.Blob)(&sidecar.Blobs[i])
			indexedHash := eth.IndexedBlobHash{Index: globalBlobIndex, Hash: h}
			s.blobStore.StoreBlob(block.Time(), indexedHash, blob)
			globalBlobIndex++
		}
	}
	return block
}

func (s *L1Miner) ActEmptyBlock(t Testing) *types.Block {
	t.Helper()
	s.ActL1StartBlock(L1SlotTime)(t)
	return s.ActL1EndBlock(t)
}

func (s *L1Miner) ActBuildToOsaka(t Testing) *types.Block {
	t.Helper()
	require.NotNil(t, s.l1Cfg.Config.OsakaTime, "cannot activate OsakaTime when it is not scheduled")
	h := s.L1Chain().CurrentHeader()
	for h.Time < *s.l1Cfg.Config.OsakaTime {
		h = s.ActEmptyBlock(t).Header()
	}
	require.True(t, s.l1Cfg.Config.IsOsaka(h.Number, h.Time), "Osaka not active at block", h.Number)
	return s.L1Chain().GetBlockByHash(h.Hash())
}

func (s *L1Miner) Close() error {
	return s.L1Replica.Close()
}

// Follow the L1 builder in Optimism #24176 and #24355. The pre-execution
// system calls occupy access index 0, followed by the transactions and the
// post-execution calls, in that order.
func (s *L1Miner) preExecution(t Testing, parent *types.Header) {
	header := s.l1BuildingHeader
	evm := vm.NewEVM(core.NewEVMBlockContext(header, s.l1Chain, nil), s.l1BuildingState, s.l1Cfg.Config, vm.Config{})
	defer evm.Release()
	s.l1AccessList = core.PreExecution(t.Ctx(), header.ParentBeaconRoot, parent, s.l1Cfg.Config, evm, header.Number, header.Time)
}

func (s *L1Miner) RemainingBlockGas() uint64 {
	header := s.l1BuildingHeader
	return s.l1GasPool.Available(s.l1Cfg.Config.IsAmsterdam(header.Number, header.Time))
}

func (s *L1Miner) applyTransaction(t Testing, tx *types.Transaction) (*types.Receipt, error) {
	header := s.l1BuildingHeader
	index := len(s.L1Transactions)
	s.l1BuildingState.SetTxContext(tx.Hash(), index, uint32(index+1))
	evm := vm.NewEVM(core.NewEVMBlockContext(header, s.l1Chain, nil), s.l1BuildingState, s.l1Cfg.Config, *s.l1Chain.GetVMConfig())
	defer evm.Release()
	receipt, accessList, err := core.ApplyTransaction(t.Ctx(), evm, s.l1GasPool, s.l1BuildingState, header, tx)
	if err != nil {
		return nil, err
	}
	if s.l1AccessList != nil {
		s.l1AccessList.Merge(accessList)
	}
	return receipt, nil
}

func (s *L1Miner) assembleBlock(t Testing, body *types.Body, logs []*types.Log) *types.Block {
	header := s.l1BuildingHeader
	evm := vm.NewEVM(core.NewEVMBlockContext(header, s.l1Chain, nil), s.l1BuildingState, s.l1Cfg.Config, vm.Config{})
	defer evm.Release()
	requests, accessList, err := core.PostExecution(t.Ctx(), s.l1Cfg.Config, header.Number, header.Time,
		logs, body.Withdrawals, evm, uint32(len(body.Transactions)+1))
	require.NoError(t, err, "L1 post-execution")
	if requests != nil {
		hash := types.CalcRequestsHash(requests)
		header.RequestsHash = &hash
	}
	if s.l1AccessList != nil {
		s.l1AccessList.Merge(accessList)
	}
	return core.AssembleBlock(s.l1Chain, header, s.l1BuildingState, body, s.l1Receipts, s.l1AccessList)
}

func (s *L1Miner) commitState() (common.Hash, error) {
	header := s.l1BuildingHeader
	rules := s.l1Cfg.Config.Rules(header.Number, true, header.Time)
	return s.l1BuildingState.Commit(rules, bigs.Uint64Strict(header.Number))
}

// CalldataIntrinsicGas is for the ordinary Istanbul-priced L2 transfers
// generated by the batcher and span-batch tests, without an access list.
func CalldataIntrinsicGas(data []byte) (uint64, error) {
	return core.IntrinsicGas(data, nil, nil, common.Address{}, &common.Address{}, nil, params.Rules{IsHomestead: true, IsIstanbul: true})
}
