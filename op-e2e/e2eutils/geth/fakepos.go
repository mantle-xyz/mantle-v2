package geth

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/beacon/engine"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/ethereum-optimism/optimism/op-service/clock"
	opeth "github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testutils"
)

type Beacon interface {
	StoreBlobsBundle(slot uint64, bundle *engine.BlobsBundle) error
}

// fakePoS is a testing-only utility to attach to Geth,
// to build a fake proof-of-stake L1 chain with fixed block time and basic lagging safe/finalized blocks.
type FakePoS struct {
	clock     clock.Clock
	eth       Backend
	log       log.Logger
	blockTime uint64

	withdrawalsIndex uint64

	finalizedDistance uint64
	safeDistance      uint64

	engineAPI EngineAPI
	sub       ethereum.Subscription

	beacon Beacon

	config *params.ChainConfig
}

type Backend interface {
	// HeaderByNumber is assumed to behave the same as go-ethereum/ethclient.Client.HeaderByNumber.
	HeaderByNumber(context.Context, *big.Int) (*types.Header, error)
}

type EngineAPI interface {
	ForkchoiceUpdatedV4(context.Context, engine.ForkchoiceStateV1, *engine.PayloadAttributes, uint64) (engine.ForkChoiceResponse, error)
	ForkchoiceUpdatedV3(context.Context, engine.ForkchoiceStateV1, *engine.PayloadAttributes) (engine.ForkChoiceResponse, error)
	ForkchoiceUpdatedV2(context.Context, engine.ForkchoiceStateV1, *engine.PayloadAttributes) (engine.ForkChoiceResponse, error)

	GetPayloadV6(engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error)
	GetPayloadV5(engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error)
	GetPayloadV4(engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error)
	GetPayloadV3(engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error)
	GetPayloadV2(engine.PayloadID) (*engine.ExecutionPayloadEnvelope, error)

	NewPayloadV5(context.Context, engine.ExecutableData, []common.Hash, *common.Hash, []hexutil.Bytes) (engine.PayloadStatusV1, error)
	NewPayloadV4(context.Context, engine.ExecutableData, []common.Hash, *common.Hash, []hexutil.Bytes) (engine.PayloadStatusV1, error)
	NewPayloadV3(context.Context, engine.ExecutableData, []common.Hash, *common.Hash) (engine.PayloadStatusV1, error)
	NewPayloadV2(context.Context, engine.ExecutableData) (engine.PayloadStatusV1, error)
}

func NewFakePoS(backend Backend, engineAPI EngineAPI, c clock.Clock, logger log.Logger, blockTime uint64, finalizedDistance uint64, beacon Beacon, config *params.ChainConfig) *FakePoS {
	return &FakePoS{
		clock:             c,
		eth:               backend,
		log:               logger,
		blockTime:         blockTime,
		finalizedDistance: finalizedDistance,
		safeDistance:      10,
		engineAPI:         engineAPI,
		beacon:            beacon,
		config:            config,
	}
}

func (f *FakePoS) FakeBeaconBlockRoot(time uint64) common.Hash {
	var dat [8]byte
	binary.LittleEndian.PutUint64(dat[:], time)
	return crypto.Keccak256Hash(dat[:])
}

// ValidatePayloadStatus rejects non-VALID Engine API responses before advancing the L1 head.
func ValidatePayloadStatus(status engine.PayloadStatusV1) error {
	if status.Status == engine.VALID {
		return nil
	}
	validationErr := "<nil>"
	if status.ValidationError != nil {
		validationErr = *status.ValidationError
	}
	return fmt.Errorf("engine payload status %q, latestValidHash=%v, validationError=%s", status.Status, status.LatestValidHash, validationErr)
}

func (f *FakePoS) Start() error {
	if advancing, ok := f.clock.(*clock.AdvancingClock); ok {
		advancing.Start()
	}
	withdrawalsRNG := rand.New(rand.NewSource(450368975843)) // avoid generating the same address as any test
	genesisHeader, err := f.eth.HeaderByNumber(context.Background(), new(big.Int))
	if err != nil {
		return fmt.Errorf("get genesis header: %w", err)
	}
	f.sub = event.NewSubscription(func(quit <-chan struct{}) error {
		// poll every half a second: enough to catch up with any block time when ticks are missed
		t := f.clock.NewTicker(time.Second / 2)
		for {
			select {
			case now := <-t.Ch():
				head, err := f.eth.HeaderByNumber(context.Background(), nil)
				if err != nil {
					f.log.Warn("Failed to obtain latest header", "err", err)
					continue
				}
				finalized, err := f.eth.HeaderByNumber(context.Background(), big.NewInt(int64(rpc.FinalizedBlockNumber)))
				if err != nil {
					finalized = genesisHeader // fallback to genesis if nothing is finalized
				}
				safe, err := f.eth.HeaderByNumber(context.Background(), big.NewInt(int64(rpc.SafeBlockNumber)))
				if err != nil { // fallback to finalized if nothing is safe
					safe = finalized
				}
				if head.Number.Uint64() > f.finalizedDistance { // progress finalized block, if we can
					finalized, err = f.eth.HeaderByNumber(context.Background(), new(big.Int).SetUint64(head.Number.Uint64()-f.finalizedDistance))
					if err != nil {
						f.log.Warn("Failed to finalized header", "err", err)
						continue
					}
				}
				if head.Number.Uint64() > f.safeDistance { // progress safe block, if we can
					safe, err = f.eth.HeaderByNumber(context.Background(), new(big.Int).SetUint64(head.Number.Uint64()-f.safeDistance))
					if err != nil {
						f.log.Warn("Failed to safe header", "err", err)
						continue
					}
				}
				// start building the block as soon as we are past the current head time
				if head.Time >= uint64(now.Unix()) {
					continue
				}
				newBlockTime := head.Time + f.blockTime
				if time.Unix(int64(newBlockTime), 0).Add(5 * time.Minute).Before(f.clock.Now()) {
					// We're a long way behind, let's skip some blocks...
					newBlockTime = uint64(f.clock.Now().Unix())
				}
				// create some random withdrawals
				withdrawals := make([]*types.Withdrawal, withdrawalsRNG.Intn(4))
				for i := 0; i < len(withdrawals); i++ {
					withdrawals[i] = &types.Withdrawal{
						Index:     f.withdrawalsIndex + uint64(i),
						Validator: withdrawalsRNG.Uint64() % 100_000_000, // 100 million fake validators
						Address:   testutils.RandomAddress(withdrawalsRNG),
						// in gwei, consensus-layer quirk. withdraw non-zero value up to 50 ETH
						Amount: uint64(withdrawalsRNG.Intn(50_000_000_000) + 1),
					}
				}
				attrs := &engine.PayloadAttributes{
					Timestamp:             newBlockTime,
					Random:                common.Hash{},
					SuggestedFeeRecipient: head.Coinbase,
					Withdrawals:           withdrawals,
				}
				parentBeaconBlockRoot := f.FakeBeaconBlockRoot(head.Time) // parent beacon block root
				nextHeight := new(big.Int).SetUint64(head.Number.Uint64() + 1)
				isCancun := f.config.IsCancun(nextHeight, newBlockTime)
				isPrague := f.config.IsPrague(nextHeight, newBlockTime)
				isOsaka := f.config.IsOsaka(nextHeight, newBlockTime)
				isAmsterdam := f.config.IsAmsterdam(nextHeight, newBlockTime)
				if isCancun {
					attrs.BeaconRoot = &parentBeaconBlockRoot
				}
				if isAmsterdam {
					slotNumber := (newBlockTime - genesisHeader.Time) / f.blockTime
					attrs.SlotNumber = &slotNumber
				}
				fcState := engine.ForkchoiceStateV1{
					HeadBlockHash:      head.Hash(),
					SafeBlockHash:      safe.Hash(),
					FinalizedBlockHash: finalized.Hash(),
				}
				var res engine.ForkChoiceResponse
				if isAmsterdam {
					res, err = f.engineAPI.ForkchoiceUpdatedV4(context.Background(), fcState, attrs, head.GasLimit)
				} else if isCancun {
					res, err = f.engineAPI.ForkchoiceUpdatedV3(context.Background(), fcState, attrs)
				} else {
					res, err = f.engineAPI.ForkchoiceUpdatedV2(context.Background(), fcState, attrs)
				}
				if err != nil {
					f.log.Error("failed to start building L1 block", "err", err)
					continue
				}
				if err := ValidatePayloadStatus(res.PayloadStatus); err != nil {
					f.log.Error("engine rejected L1 forkchoice update", "err", err)
					continue
				}
				if res.PayloadID == nil {
					f.log.Error("failed to start block building", "res", res)
					continue
				}
				// wait with sealing, if we are not behind already
				delay := time.Unix(int64(newBlockTime), 0).Sub(f.clock.Now())
				tim := f.clock.NewTimer(delay)
				select {
				case <-tim.Ch():
					// no-op
				case <-quit:
					tim.Stop()
					return nil
				}
				var envelope *engine.ExecutionPayloadEnvelope
				if isAmsterdam {
					envelope, err = f.engineAPI.GetPayloadV6(*res.PayloadID)
				} else if isOsaka {
					envelope, err = f.engineAPI.GetPayloadV5(*res.PayloadID)
				} else if isPrague {
					envelope, err = f.engineAPI.GetPayloadV4(*res.PayloadID)
				} else if isCancun {
					envelope, err = f.engineAPI.GetPayloadV3(*res.PayloadID)
				} else {
					envelope, err = f.engineAPI.GetPayloadV2(*res.PayloadID)
				}
				if err != nil {
					f.log.Error("failed to finish building L1 block", "err", err)
					continue
				}

				blobHashes := make([]common.Hash, 0) // must be non-nil even when empty, due to geth engine API checks
				if envelope.BlobsBundle != nil {
					for _, commitment := range envelope.BlobsBundle.Commitments {
						if len(commitment) != 48 {
							f.log.Error("got malformed kzg commitment from engine", "commitment", commitment)
							break
						}
						blobHashes = append(blobHashes, opeth.KZGToVersionedHash(*(*[48]byte)(commitment)))
					}
					if len(blobHashes) != len(envelope.BlobsBundle.Commitments) {
						f.log.Error("invalid or incomplete blob data", "collected", len(blobHashes), "engine", len(envelope.BlobsBundle.Commitments))
						continue
					}
				}

				// Forward the EIP-7685 execution requests the payload committed to: the block's
				// RequestsHash is derived from them, so an empty list makes geth recompute a
				// different hash and reject the block once any request is produced.
				executionRequests := make([]hexutil.Bytes, len(envelope.Requests))
				for i, req := range envelope.Requests {
					executionRequests[i] = req
				}

				var payloadStatus engine.PayloadStatusV1
				if isAmsterdam {
					payloadStatus, err = f.engineAPI.NewPayloadV5(context.Background(), *envelope.ExecutionPayload, blobHashes, &parentBeaconBlockRoot, executionRequests)
				} else if isPrague {
					payloadStatus, err = f.engineAPI.NewPayloadV4(context.Background(), *envelope.ExecutionPayload, blobHashes, &parentBeaconBlockRoot, executionRequests)
				} else if isCancun {
					payloadStatus, err = f.engineAPI.NewPayloadV3(context.Background(), *envelope.ExecutionPayload, blobHashes, &parentBeaconBlockRoot)
				} else {
					payloadStatus, err = f.engineAPI.NewPayloadV2(context.Background(), *envelope.ExecutionPayload)
				}
				if err != nil {
					f.log.Error("failed to insert built L1 block", "err", err)
					continue
				}
				if err := ValidatePayloadStatus(payloadStatus); err != nil {
					f.log.Error("engine rejected built L1 payload", "err", err, "block", envelope.ExecutionPayload.BlockHash)
					continue
				}
				headBlockHash := envelope.ExecutionPayload.BlockHash

				if envelope.BlobsBundle != nil {
					slot := (envelope.ExecutionPayload.Timestamp - genesisHeader.Time) / f.blockTime
					if f.beacon == nil {
						f.log.Error("no blobs storage available")
						continue
					}
					if err := f.beacon.StoreBlobsBundle(slot, envelope.BlobsBundle); err != nil {
						f.log.Error("failed to persist blobs-bundle of block, not making block canonical now", "err", err)
						continue
					}
				}
				finalFcState := engine.ForkchoiceStateV1{
					HeadBlockHash:      headBlockHash,
					SafeBlockHash:      safe.Hash(),
					FinalizedBlockHash: finalized.Hash(),
				}
				if isAmsterdam {
					res, err = f.engineAPI.ForkchoiceUpdatedV4(context.Background(), finalFcState, nil, 0)
				} else {
					res, err = f.engineAPI.ForkchoiceUpdatedV3(context.Background(), finalFcState, nil)
				}
				if err != nil {
					f.log.Error("failed to make built L1 block canonical", "err", err)
					continue
				}
				if err := ValidatePayloadStatus(res.PayloadStatus); err != nil {
					f.log.Error("engine rejected final L1 forkchoice update", "err", err)
					continue
				}
				// Increment global withdrawals index in the CL.
				// The EL doesn't really care about the value,
				// but it's nice to mock something consistent with the CL specs.
				f.withdrawalsIndex += uint64(len(withdrawals))
			case <-quit:
				return nil
			}
		}
	})
	return nil
}

func (f *FakePoS) Stop() error {
	if f.sub == nil || f.clock == nil {
		return errors.New("fakePoS not started, but stop was called")
	}
	f.sub.Unsubscribe()
	if advancing, ok := f.clock.(*clock.AdvancingClock); ok {
		advancing.Stop()
	}
	return nil
}
