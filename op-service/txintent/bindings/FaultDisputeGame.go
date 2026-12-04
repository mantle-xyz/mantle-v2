package bindings

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

type ClaimData struct {
	ParentIndex *big.Int
	CounteredBy common.Address
	Claimant    common.Address
	Bond        *big.Int
	Claim       common.Hash
	Position    *big.Int
	Clock       *big.Int
}

type FaultDisputeGame struct {
	// IDisputeGame.sol read methods
	L1Head           func() TypedCall[common.Hash] `sol:"l1Head"`
	L2SequenceNumber func() TypedCall[*big.Int]    `sol:"l2SequenceNumber"`
	Status           func() TypedCall[uint8]       `sol:"status"`
	GameType         func() TypedCall[uint32]      `sol:"gameType"`

	// IFaultDisputeGame.sol read methods
	AbsolutePrestate       func() TypedCall[common.Hash]                                              `sol:"absolutePrestate"`
	ClaimDataLen           func() TypedCall[*big.Int]                                                 `sol:"claimDataLen"`
	ClaimData              func(*big.Int) TypedCall[ClaimData]                                        `sol:"claimData"`
	GetRequiredBond        func(position *Uint128) TypedCall[*big.Int]                                `sol:"getRequiredBond"`
	MaxGameDepth           func() TypedCall[*big.Int]                                                 `sol:"maxGameDepth"`
	SplitDepth             func() TypedCall[*big.Int]                                                 `sol:"splitDepth"`
	SubGame                func(parentClaimIndex *big.Int, subGameIndex *big.Int) TypedCall[*big.Int] `sol:"subgame"`
	MaxClockDuration       func() TypedCall[uint64]                                                   `sol:"maxClockDuration"`
	StartingBlockNumber    func() TypedCall[uint64]                                                   `sol:"startingBlockNumber"`
	StartingSequenceNumber func() TypedCall[uint64]                                                   `sol:"startingSequenceNumber"`

	// IFaultDisputeGame.sol write methods
	Move   func(targetClaim common.Hash, targetClaimIndex *big.Int, newClaim common.Hash, isAttack bool) TypedCall[any] `sol:"move"`
	Attack func(targetClaim common.Hash, targetClaimIndex *big.Int, counterClaim common.Hash) TypedCall[any]            `sol:"attack"`
	Defend func(targetClaim common.Hash, targetClaimIndex *big.Int, supportingClaim common.Hash) TypedCall[any]         `sol:"defend"`
}

func NewFaultDisputeGame(opts ...CallFactoryOption) *FaultDisputeGame {
	fdg := NewBindings[FaultDisputeGame](opts...)
	return &fdg
}
