package derive

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-service/testutils"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
)

// TestUserDeposits_Ignores7708TransferLog mixes a real deposit with EIP-7708
// transfers from the system and portal addresses. Only the deposit should
// reach the deposit decoder, even when the emitting address matches.
func TestUserDeposits_Ignores7708TransferLog(t *testing.T) {
	rng := rand.New(rand.NewSource(1234))
	blockHash := testutils.RandomHash(rng)

	// 1) A genuine deposit log emitted by the deposit contract.
	source := UserDepositSource{L1BlockHash: blockHash, LogIndex: 0}
	realDep := testutils.GenerateDeposit(source.SourceHash(), rng)
	depLog, err := MarshalDepositLogEventV0(MockDepositContractAddr, realDep)
	require.NoError(t, err)
	depLog.TxIndex = 0
	depLog.Index = 0
	depLog.BlockHash = blockHash

	// 2) A system transfer constructed by the L1 client.
	sysTransfer := types.EthTransferLog(
		testutils.RandomAddress(rng),
		testutils.RandomAddress(rng),
		uint256.NewInt(1_000_000_000),
	)
	sysTransfer.TxIndex = 0
	sysTransfer.Index = 1
	sysTransfer.BlockHash = blockHash

	// 3) Adversarial: the SAME 7708 Transfer shape but planted AT the deposit-contract
	//    address, to defeat the address clause and force the topic0/topic-count clauses
	//    to do the filtering.
	advTransfer := types.EthTransferLog(
		testutils.RandomAddress(rng),
		testutils.RandomAddress(rng),
		uint256.NewInt(2_000_000_000),
	)
	advTransfer.Address = MockDepositContractAddr
	advTransfer.TxIndex = 0
	advTransfer.Index = 2
	advTransfer.BlockHash = blockHash

	// Check the L1 transfer signature independently of the deposit selector.
	require.Equal(t, params.SystemAddress, sysTransfer.Address)
	require.Len(t, sysTransfer.Topics, 3)
	require.Equal(t, params.EthTransferLogEvent, sysTransfer.Topics[0])
	require.NotEqual(t, DepositEventABIHash, params.EthTransferLogEvent,
		"deposit selector must differ from the EIP-7708 Transfer selector")

	receipts := []*types.Receipt{
		{
			Type:             types.DynamicFeeTxType,
			Status:           types.ReceiptStatusSuccessful,
			Logs:             []*types.Log{sysTransfer, depLog, advTransfer},
			BlockHash:        blockHash,
			TransactionIndex: 0,
		},
	}

	got, err := UserDeposits(receipts, MockDepositContractAddr)
	require.NoError(t, err, "7708 Transfer logs must be filtered out, not parsed as deposits")
	require.Len(t, got, 1, "exactly the one real deposit must be derived")
	require.Equal(t, realDep, got[0], "derived deposit fields must match the real deposit")
}

// TestUnmarshalDepositLogEvent_Rejects7708Shape pins the lower-level guard: even if
// a 7708 Transfer log were somehow handed straight to the deposit decoder, it is
// rejected because it carries 3 topics, not the 4 a TransactionDeposited event has
// (deposit_log.go:37-39). This is the invariant that makes the address/topic0 filter
// in UserDeposits fail-safe rather than merely fail-open-with-garbage.
func TestUnmarshalDepositLogEvent_Rejects7708Shape(t *testing.T) {
	transfer := types.EthTransferLog(
		common.BigToAddress(big.NewInt(0x1111)),
		common.BigToAddress(big.NewInt(0x2222)),
		uint256.NewInt(42),
	)
	_, err := UnmarshalDepositLogEvent(transfer)
	require.Error(t, err, "a 3-topic 7708 Transfer log must not decode as a 4-topic deposit")
}
