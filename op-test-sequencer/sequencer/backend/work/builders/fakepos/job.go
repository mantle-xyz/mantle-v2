package fakepos

import (
	"context"
	"encoding/binary"
	"errors"
	"math/big"
	"math/rand"
	"sync"
	"time"

	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/geth"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testutils"
	"github.com/ethereum-optimism/optimism/op-test-sequencer/sequencer/backend/work"
	"github.com/ethereum-optimism/optimism/op-test-sequencer/sequencer/seqtypes"
	"github.com/ethereum/go-ethereum/beacon/engine"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rpc"
)

type FakePoSEnvelope struct {
	engine.ExecutionPayloadEnvelope
}

func (e *FakePoSEnvelope) ID() eth.BlockID {
	return eth.BlockID{Hash: e.ExecutionPayload.BlockHash, Number: e.ExecutionPayload.Number}
}

func (e *FakePoSEnvelope) String() string {
	return e.ID().String()
}

type Job struct {
	id     seqtypes.BuildJobID
	mu     sync.Mutex
	logger log.Logger

	b *Builder

	parent   common.Hash
	envelope *engine.ExecutionPayloadEnvelope

	head      *types.Header
	safe      *types.Header
	finalized *types.Header

	parentBeaconBlockRoot common.Hash

	// fork flags for the block being built; computed in Open, reused in Seal to
	// select the engine-API version for newPayload/forkchoiceUpdated.
	isCancun    bool
	isPrague    bool
	isAmsterdam bool
}

func (j *Job) ID() seqtypes.BuildJobID {
	return j.id
}

func (j *Job) Cancel(ctx context.Context) error {
	return nil
}

func (j *Job) setHeadSafeAndFinalized() {
	var err error
	j.head, err = j.b.blockchain.HeaderByNumber(context.Background(), nil)
	if err != nil {
		panic("chain head not found")
	}
	if j.parent != (common.Hash{}) {
		j.head, err = j.b.blockchain.HeaderByHash(context.Background(), j.parent) // override head if parent is set
		if err != nil {
			panic("chain head's parent not found")
		}
	}

	j.finalized, err = j.b.blockchain.HeaderByNumber(context.Background(), new(big.Int).SetInt64(int64(rpc.FinalizedBlockNumber)))
	if err != nil { // fallback to genesis if nothing is finalized
		j.finalized = j.b.genesis
	}
	j.safe, err = j.b.blockchain.HeaderByNumber(context.Background(), new(big.Int).SetInt64(int64(rpc.SafeBlockNumber)))
	if err != nil { // fallback to finalized if nothing is safe
		j.safe = j.finalized
	}

	if j.head.Number.Uint64() > j.b.finalizedDistance { // progress finalized block, if we can
		j.finalized, err = j.b.blockchain.HeaderByNumber(context.Background(), new(big.Int).SetUint64(j.head.Number.Uint64()-j.b.finalizedDistance))
		if err != nil {
			panic("no block found finalizedDistance behind head")
		}
	}
	if j.head.Number.Uint64() > j.b.safeDistance { // progress safe block, if we can
		j.safe, err = j.b.blockchain.HeaderByNumber(context.Background(), new(big.Int).SetUint64(j.head.Number.Uint64()-j.b.safeDistance))
		if err != nil {
			panic("no block found safeDistance behind head")
		}
	}

	j.parentBeaconBlockRoot = fakeBeaconBlockRoot(j.head.Time) // parent beacon block root
}

func (j *Job) Open(ctx context.Context) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.logger.Info("Open job", "id", j.id)

	j.envelope = nil
	j.setHeadSafeAndFinalized()

	newBlockTime := j.head.Time + j.b.blockTime

	// Select the fork for the block we are about to build. This must run for every
	// path (including reorg rebuilds), so Seal picks the matching newPayload /
	// forkchoiceUpdated version and Open sets the right payload attributes.
	nextHeight := new(big.Int).SetUint64(j.head.Number.Uint64() + 1)
	cfg := j.b.config
	j.isCancun = cfg.IsCancun(nextHeight, newBlockTime)
	j.isPrague = cfg.IsPrague(nextHeight, newBlockTime)
	isOsaka := cfg.IsOsaka(nextHeight, newBlockTime)
	j.isAmsterdam = cfg.IsAmsterdam(nextHeight, newBlockTime)

	// Build every sibling through the EL, including before Amsterdam. Rehashing a
	// cached payload by hand can invalidate its blob hashes, requests or access list.
	parent := j.head.Hash()
	j.b.mu.Lock()
	attempt := j.b.builds[parent]
	j.b.builds[parent]++
	withdrawalsIndex := j.b.withdrawalsIndex
	j.b.mu.Unlock()

	feeRecipient := j.head.Coinbase
	// Keep the original recipient for the first block. Each subsequent candidate
	// must differ even if the timestamp, transactions and withdrawals are identical.
	binary.BigEndian.PutUint64(feeRecipient[12:], binary.BigEndian.Uint64(feeRecipient[12:])^attempt)
	var envelope *engine.ExecutionPayloadEnvelope
	attrs := &engine.PayloadAttributes{
		Timestamp:             newBlockTime,
		Random:                common.Hash{},
		SuggestedFeeRecipient: feeRecipient,
		Withdrawals:           randomWithdrawals(withdrawalsIndex),
	}
	if j.isCancun {
		attrs.BeaconRoot = &j.parentBeaconBlockRoot
	}
	if j.isAmsterdam {
		slotNumber := (newBlockTime - j.b.genesis.Time) / j.b.blockTime
		attrs.SlotNumber = &slotNumber
		attrs.TargetGasLimit = &j.head.GasLimit
	}
	fcState := engine.ForkchoiceStateV1{
		HeadBlockHash:      j.head.Hash(),
		SafeBlockHash:      j.safe.Hash(),
		FinalizedBlockHash: j.finalized.Hash(),
	}
	j.logger.Info("ForkchoiceUpdated (start build)", "fcState", fcState, "isOsaka", isOsaka, "isAmsterdam", j.isAmsterdam)

	var res engine.ForkChoiceResponse
	var err error
	if j.isAmsterdam {
		res, err = j.b.engine.ForkchoiceUpdatedV4(ctx, fcState, attrs)
	} else if j.isCancun {
		res, err = j.b.engine.ForkchoiceUpdatedV3(ctx, fcState, attrs)
	} else {
		res, err = j.b.engine.ForkchoiceUpdatedV2(ctx, fcState, attrs)
	}
	if err != nil {
		j.logger.Error("failed to start building L1 block", "err", err)
		return err
	}
	if err := geth.ValidatePayloadStatus(res.PayloadStatus); err != nil {
		j.logger.Error("engine rejected L1 forkchoice update (start build)", "err", err)
		return err
	}
	if res.PayloadID == nil {
		j.logger.Error("failed to start block building", "res", res)
		return errors.New("failed to start block building")
	}

	j.logger.Info("got res.payloadID", "res.payloadID", res.PayloadID)

	// wait for the block building to finish
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(100 * time.Millisecond):
	}

	if j.isAmsterdam {
		envelope, err = j.b.engine.GetPayloadV6(ctx, *res.PayloadID)
	} else if isOsaka {
		envelope, err = j.b.engine.GetPayloadV5(ctx, *res.PayloadID)
	} else if j.isPrague {
		envelope, err = j.b.engine.GetPayloadV4(ctx, *res.PayloadID)
	} else if j.isCancun {
		envelope, err = j.b.engine.GetPayloadV3(ctx, *res.PayloadID)
	} else {
		envelope, err = j.b.engine.GetPayloadV2(ctx, *res.PayloadID)
	}
	if err != nil {
		j.logger.Error("failed to finish building L1 block", "err", err)
		return err
	}

	if envelope == nil || envelope.ExecutionPayload == nil || envelope.ExecutionPayload.ParentHash != parent {
		return errors.New("engine returned missing payload or unexpected parent")
	}
	j.envelope = envelope
	j.logger.Info("final envelope", "envelope", envelope)

	return nil
}

func (j *Job) Seal(ctx context.Context) (work.Block, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	envelope := j.envelope
	if envelope == nil {
		return nil, errors.New("no envelope found")
	}

	blobHashes := make([]common.Hash, 0) // must be non-nil even when empty, due to geth engine API checks
	if envelope.BlobsBundle != nil {
		for _, commitment := range envelope.BlobsBundle.Commitments {
			if len(commitment) != 48 {
				j.logger.Error("got malformed kzg commitment from engine", "commitment", commitment)
				break
			}
			blobHashes = append(blobHashes, eth.KZGToVersionedHash(*(*[48]byte)(commitment)))
		}
		if len(blobHashes) != len(envelope.BlobsBundle.Commitments) {
			j.logger.Error("invalid or incomplete blob data", "collected", len(blobHashes), "engine", len(envelope.BlobsBundle.Commitments))
			return nil, errors.New("invalid or incomplete blob data")
		}
	}

	j.logger.Info("about to insert payload into the chain", "envelope-hash", envelope.ExecutionPayload.BlockHash, "txs", len(envelope.ExecutionPayload.Transactions))

	// Forward the EIP-7685 execution requests the payload actually committed to. The block's
	// RequestsHash is derived from them, so substituting an empty list makes geth recompute a
	// different hash, mismatch data.BlockHash and reject the block as INVALID the moment the
	// chain produces any deposit, withdrawal or consolidation request.
	executionRequests := make([]hexutil.Bytes, len(envelope.Requests))
	for i, req := range envelope.Requests {
		executionRequests[i] = req
	}

	var payloadStatus engine.PayloadStatusV1
	var err error
	if j.isAmsterdam {
		payloadStatus, err = j.b.engine.NewPayloadV5(ctx, *envelope.ExecutionPayload, blobHashes, &j.parentBeaconBlockRoot, executionRequests)
	} else if j.isPrague {
		payloadStatus, err = j.b.engine.NewPayloadV4(ctx, *envelope.ExecutionPayload, blobHashes, &j.parentBeaconBlockRoot, executionRequests)
	} else if j.isCancun {
		payloadStatus, err = j.b.engine.NewPayloadV3(ctx, *envelope.ExecutionPayload, blobHashes, &j.parentBeaconBlockRoot)
	} else {
		payloadStatus, err = j.b.engine.NewPayloadV2(ctx, *envelope.ExecutionPayload)
	}
	if err != nil {
		j.logger.Error("failed to insert built L1 block", "err", err)
		return nil, err
	}
	if err := geth.ValidatePayloadStatus(payloadStatus); err != nil {
		j.logger.Error("engine rejected built L1 payload", "err", err, "block", envelope.ExecutionPayload.BlockHash)
		return nil, err
	}

	if envelope.BlobsBundle != nil {
		slot := (envelope.ExecutionPayload.Timestamp - j.b.genesis.Time) / j.b.blockTime
		if j.b.beacon == nil {
			j.logger.Error("no blobs storage available")
			return nil, errors.New("no blobs storage available")
		}
		if err := j.b.beacon.StoreBlobsBundle(slot, envelope.BlobsBundle); err != nil {
			j.logger.Error("failed to persist blobs-bundle of block, not making block canonical now", "err", err)
			return nil, err
		}
	}

	j.logger.Info("about to forkchoice update", "safe", j.safe.Hash(), "finalized", j.finalized.Hash(), "head", envelope.ExecutionPayload.BlockHash)

	finalFcState := engine.ForkchoiceStateV1{
		HeadBlockHash:      envelope.ExecutionPayload.BlockHash,
		SafeBlockHash:      j.safe.Hash(),
		FinalizedBlockHash: j.finalized.Hash(),
	}
	var fcRes engine.ForkChoiceResponse
	if j.isAmsterdam {
		fcRes, err = j.b.engine.ForkchoiceUpdatedV4(ctx, finalFcState, nil)
	} else {
		fcRes, err = j.b.engine.ForkchoiceUpdatedV3(ctx, finalFcState, nil)
	}
	if err != nil {
		j.logger.Error("failed to make built L1 block canonical", "err", err)
		return nil, err
	}
	if err := geth.ValidatePayloadStatus(fcRes.PayloadStatus); err != nil {
		j.logger.Error("engine rejected final L1 forkchoice update", "err", err)
		return nil, err
	}

	j.b.mu.Lock()
	j.b.withdrawalsIndex += uint64(len(envelope.ExecutionPayload.Withdrawals))
	j.b.mu.Unlock()
	return &FakePoSEnvelope{ExecutionPayloadEnvelope: *envelope}, nil
}

func (job *Job) String() string {
	return job.id.String()
}

func (job *Job) Close() {
}

func (job *Job) IncludeTx(ctx context.Context, tx hexutil.Bytes) error {
	return errors.New("not implemented")
}

var _ work.BuildJob = (*Job)(nil)

func fakeBeaconBlockRoot(time uint64) common.Hash {
	var dat [8]byte
	binary.LittleEndian.PutUint64(dat[:], time)
	return crypto.Keccak256Hash(dat[:])
}

func randomWithdrawals(startIndex uint64) []*types.Withdrawal {
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	withdrawals := make([]*types.Withdrawal, r.Intn(4))
	for i := 0; i < len(withdrawals); i++ {
		withdrawals[i] = &types.Withdrawal{
			Index:     startIndex + uint64(i),
			Validator: r.Uint64() % 100_000_000, // 100 million fake validators
			Address:   testutils.RandomAddress(r),
			Amount:    uint64(r.Intn(50_000_000_000) + 1),
		}
	}
	return withdrawals
}
