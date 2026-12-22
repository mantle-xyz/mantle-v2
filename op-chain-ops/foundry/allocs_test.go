package foundry

import (
	"encoding/json"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/triedb"
	"github.com/ethereum/go-ethereum/triedb/hashdb"
	"github.com/stretchr/testify/require"
)

func TestForgeAllocs_FromState(t *testing.T) {
	alice := common.HexToAddress("0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266")
	bob := common.HexToAddress("0x70997970C51812dc3A010C7d01b50e0d17dc79C8")
	contract := common.HexToAddress("0xCcCCccccCCCCcCCCCCCcCcCccCcCCCcCcccccccC")
	genesis := core.Genesis{
		Config: params.AllEthashProtocolChanges,
		Alloc: types.GenesisAlloc{
			alice: {Balance: big.NewInt(123), Nonce: 42},
			bob:   {Balance: big.NewInt(100), Nonce: 1, Storage: map[common.Hash]common.Hash{{0x42}: {7}}},
			contract: {
				Balance: big.NewInt(0), Nonce: 30, Code: []byte{10, 11, 12, 13, 14},
				Storage: map[common.Hash]common.Hash{
					{0xa}:                                 {1},
					crypto.Keccak256Hash([]byte("hello")): crypto.Keccak256Hash([]byte("world")),
				},
			},
		},
	}
	// FromState requires a committed trie with account and storage preimages.
	db := rawdb.NewMemoryDatabase()
	defer db.Close()
	trie := triedb.NewDatabase(db, &triedb.Config{Preimages: true, HashDB: hashdb.Defaults})
	defer trie.Close()
	block, err := genesis.Commit(db, trie, nil)
	require.NoError(t, err)
	st, err := state.New(block.Root(), state.NewDatabase(trie, nil))
	require.NoError(t, err)

	var allocs ForgeAllocs
	require.NoError(t, allocs.FromState(st))

	require.Len(t, allocs.Accounts, 3)

	require.Contains(t, allocs.Accounts, alice)
	require.Nil(t, allocs.Accounts[alice].Code)
	require.Nil(t, allocs.Accounts[alice].Storage)
	require.Equal(t, "123", allocs.Accounts[alice].Balance.String())
	require.Equal(t, uint64(42), allocs.Accounts[alice].Nonce)

	require.Contains(t, allocs.Accounts, bob)
	require.Nil(t, allocs.Accounts[bob].Code)
	require.Len(t, allocs.Accounts[bob].Storage, 1)
	require.Equal(t, common.Hash{0: 7}, allocs.Accounts[bob].Storage[common.Hash{0: 0x42}])
	require.Equal(t, "100", allocs.Accounts[bob].Balance.String())
	require.Equal(t, uint64(1), allocs.Accounts[bob].Nonce)

	require.Contains(t, allocs.Accounts, contract)
	require.Equal(t, []byte{10, 11, 12, 13, 14}, allocs.Accounts[contract].Code)
	require.Len(t, allocs.Accounts[contract].Storage, 2)
	require.Equal(t, common.Hash{0: 1}, allocs.Accounts[contract].Storage[common.Hash{0: 0xa}])
	require.Equal(t, crypto.Keccak256Hash([]byte("world")),
		allocs.Accounts[contract].Storage[crypto.Keccak256Hash([]byte("hello"))])
	require.Equal(t, "0", allocs.Accounts[contract].Balance.String())
	require.Equal(t, uint64(30), allocs.Accounts[contract].Nonce)
}

func TestForgeAllocs_Marshaling(t *testing.T) {
	data := &ForgeAllocs{
		Accounts: map[common.Address]types.Account{
			common.HexToAddress("0x12345"): {
				Balance: big.NewInt(12345),
				Code:    []byte{0x01, 0x02, 0x03},
				Nonce:   123,
				Storage: map[common.Hash]common.Hash{
					common.HexToHash("0x12345"): common.HexToHash("0x12345"),
				},
			},
		},
	}

	out, err := json.Marshal(data)
	require.NoError(t, err)

	var in ForgeAllocs
	require.NoError(t, json.Unmarshal(out, &in))
}

type failedStateDump struct{ err error }

func (d failedStateDump) DumpToCollector(state.DumpCollector, *state.DumpConfig) ([]byte, error) {
	return nil, d.err
}

func TestForgeAllocs_StateDumpFailure(t *testing.T) {
	prev := common.Address{1}
	allocs := ForgeAllocs{Accounts: types.GenesisAlloc{prev: {Nonce: 42}}}
	err := errors.New("cannot open account iterator")
	require.ErrorIs(t, allocs.FromState(failedStateDump{err: err}), err)
	require.Equal(t, uint64(42), allocs.Accounts[prev].Nonce)
}
