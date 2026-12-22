package forge

import (
	"context"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

func TestGenesisState(t *testing.T) {
	sender := common.Address{1}
	state := NewGenesisState(sender, 900, true)
	state.Allocs.Accounts[sender] = types.Account{Nonce: 3, Code: []byte{1}, Balance: big.NewInt(1)}
	amt := new(big.Int).Lsh(big.NewInt(1), 200)
	state.SetBalance(sender, amt)
	amt.SetInt64(0)
	require.Equal(t, 201, state.Allocs.Accounts[sender].Balance.BitLen())
	require.EqualValues(t, 3, state.Allocs.Accounts[sender].Nonce)
	state.Wipe(sender)
	require.Empty(t, state.Allocs.Accounts)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := NewGenesisBundle(ctx, fstest.MapFS{}, state)
	require.ErrorIs(t, err, context.Canceled)
	_, err = NewGenesisBundle(t.Context(), nil, state)
	require.ErrorContains(t, err, "missing L1 genesis")
}

func TestGenesisBundleStateAcrossScripts(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Forge and solc")
	}
	dir := t.TempDir()
	// Supply only a compiled artifact. Two invocations must CREATE at nonces
	// zero and one. A reverted call must leave the previous state intact.
	source := `// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;
interface Vm {
 function broadcast(address sender) external;
}
contract Child {uint256 public value=42;}
contract Stage {
 Vm constant vm=Vm(address(uint160(uint256(keccak256("hevm cheat code")))));
 function run() external returns(address){
  require(block.chainid==900 && block.number==0 && block.timestamp==0, "unexpected block");
  require(msg.sender==tx.origin,"wrong sender");
  vm.broadcast(msg.sender);
  return address(new Child());
 }
}`
	require.NoError(t, os.Mkdir(filepath.Join(dir, "src"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "Stage.s.sol"), []byte(source), 0600))
	client := NewClient(PathBinary())
	client.Env = ScriptEnv()
	client.Wd = dir
	require.NoError(t, client.Build(t.Context(), "--offline"))
	data, err := os.ReadFile(filepath.Join(dir, "out", "Stage.s.sol", "Stage.json"))
	require.NoError(t, err)
	sender := common.Address{1}
	state := NewGenesisState(sender, 900, true)
	balance := new(big.Int).Lsh(big.NewInt(1), 200)
	state.SetBalance(sender, balance)
	bundle, err := NewGenesisBundle(t.Context(), fstest.MapFS{"Stage.s.sol/Stage.json": {Data: data}}, state)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, bundle.Close()); require.NoDirExists(t, bundle.dir) })
	for nonce := uint64(0); nonce < 2; nonce++ {
		result, err := bundle.Run(t.Context(), "Stage", crypto.Keccak256([]byte("run()"))[:4])
		require.NoError(t, err)
		require.Equal(t, crypto.CreateAddress(sender, nonce), common.BytesToAddress(result))
		require.Equal(t, nonce+1, state.Allocs.Accounts[sender].Nonce)
		require.Zero(t, balance.Cmp(state.Allocs.Accounts[sender].Balance))
	}
	for nonce := uint64(0); nonce < 2; nonce++ {
		acc := state.Allocs.Accounts[crypto.CreateAddress(sender, nonce)]
		require.NotEmpty(t, acc.Code)
		require.Equal(t, common.Hash{31: 42}, acc.Storage[common.Hash{}])
	}
	before, err := json.Marshal(state.Allocs)
	require.NoError(t, err)
	_, err = bundle.Run(t.Context(), "Stage", []byte{0xff, 0xff, 0xff, 0xff})
	require.Error(t, err)
	after, err := json.Marshal(state.Allocs)
	require.NoError(t, err)
	require.Equal(t, before, after)
}
