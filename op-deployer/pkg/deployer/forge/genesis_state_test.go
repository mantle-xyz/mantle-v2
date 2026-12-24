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

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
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
	require.ErrorContains(t, err, "local forge-artifacts directory")
}

func TestGenesisBundleStateAcrossScripts(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Forge and solc")
	}
	dir := t.TempDir()
	// Two native invocations must CREATE at nonces
	// zero and one. A reverted call must leave the previous state intact.
	source := `// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;
interface Vm {
 function broadcast(address sender) external;
 function loadAllocs(string calldata) external;
 function dumpState(string calldata) external;
 function envString(string calldata) external returns(string memory);
 function writeFile(string calldata,string calldata) external;
 function toString(uint256) external returns(string memory);
 function getNonce(address) external returns(uint64);
}
contract Child {uint256 public value=42;}
contract Stage {
 Vm constant vm=Vm(address(uint160(uint256(keccak256("hevm cheat code")))));
 uint256 private initialized = 7;
 function runWithBytes(bytes calldata data) external returns(bytes memory){
  require(initialized == 7 && data.length == 0, "bad initial state or input");
  vm.loadAllocs(vm.envString("OP_DEPLOYER_STATE_IN"));
  require(block.chainid==900 && block.number==0 && block.timestamp==0, "unexpected block");
  require(msg.sender==tx.origin,"wrong sender");
  vm.broadcast(msg.sender);
  address result=address(new Child());
  vm.dumpState(vm.envString("OP_DEPLOYER_STATE_OUT"));
  vm.writeFile(vm.envString("OP_DEPLOYER_SENDER_OUT"),string.concat('{"nonce":"',vm.toString(vm.getNonce(msg.sender)),'","balance":"',vm.toString(msg.sender.balance),'"}'));
  return abi.encode(result);
 }
}`
	require.NoError(t, os.Mkdir(filepath.Join(dir, "src"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "Stage.s.sol"), []byte(source), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "foundry.toml"), []byte("[profile.default]\nout = 'forge-artifacts'\n"), 0600))
	client, err := NewStandardClient(dir)
	require.NoError(t, err)
	require.NoError(t, client.Build(t.Context(), "--offline"))
	artifacts := foundry.OpenArtifactsDir(filepath.Join(dir, "forge-artifacts"))

	// Resolve Forge before switching to a home with conflicting compiler settings.
	t.Setenv("PATH", filepath.Dir(client.Binary.Path())+string(os.PathListSeparator)+os.Getenv("PATH"))
	home := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(home, ".foundry"), 0o700))
	profile := "[profile.default]\nsolc = \"0.8.29\"\noptimizer = true\nvia_ir = true\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, ".foundry", "foundry.toml"), []byte(profile), 0o600))
	t.Setenv("HOME", home)

	sender := common.Address{1}
	state := NewGenesisState(sender, 900, true)
	balance := new(big.Int).Lsh(big.NewInt(1), 200)
	state.SetBalance(sender, balance)
	bundle, err := NewGenesisBundle(t.Context(), artifacts.FS, state)
	require.NoError(t, err)
	for nonce := uint64(0); nonce < 2; nonce++ {
		result, err := bundle.Run(t.Context(), "Stage", nil)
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
	// A missing cache must not trigger a local compile or advance state.
	require.NoError(t, os.Remove(filepath.Join(dir, "cache", "solidity-files-cache.json")))
	_, err = bundle.Run(t.Context(), "Stage", nil)
	require.ErrorContains(t, err, "cache")
	after, err := json.Marshal(state.Allocs)
	require.NoError(t, err)
	require.Equal(t, before, after)
}
