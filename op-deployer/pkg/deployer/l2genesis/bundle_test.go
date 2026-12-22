package l2genesis

import (
	"context"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
)

func TestEncodeRunRejectsMismatchedArtifact(t *testing.T) {
	contract, err := abi.JSON(strings.NewReader(`[{"type":"function","name":"run","inputs":[{"name":"input","type":"tuple","components":[{"name":"owner","type":"address"},{"name":"vault","type":"address"},{"name":"amount","type":"uint256"}]}]}]`))
	require.NoError(t, err)
	_, err = encodeRun(contract, struct {
		Vault, Owner common.Address
		Amount       *big.Int
	}{})
	require.ErrorContains(t, err, "incompatible L2Genesis field 0")
	_, err = encodeRun(contract, struct {
		Owner, Vault common.Address
		Amount       *big.Int
	}{})
	require.ErrorContains(t, err, "missing L2Genesis field Amount")
	_, err = encodeRun(contract, struct {
		Owner, Vault common.Address
		Amount       uint64
	}{})
	require.ErrorContains(t, err, "does not match uint256")
	_, err = encodeRun(contract, Input{})
	require.ErrorContains(t, err, "incompatible L2Genesis input")
	_, err = encodeRun(abi.ABI{}, Input{})
	require.ErrorContains(t, err, "expected run")
}

func TestBundleIsolation(t *testing.T) {
	src := fstest.MapFS{
		"A.sol/A.json":        {Data: []byte("artifact")},
		"cache/file.json":     {},
		"foundry.toml":        {},
		".env":                {},
		"B.sol/ignored.sol":   {},
		"A.sol/unrelated.txt": {},
	}
	dir, err := forge.PrepareBundle(t.Context(), src, "BundleGenesis.s.sol", bundleScript)
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	dir = filepath.Join(dir, "forge-artifacts")
	data, err := os.ReadFile(filepath.Join(dir, "A.sol/A.json"))
	require.NoError(t, err)
	require.Equal(t, "artifact", string(data))
	for name := range src {
		if name != "A.sol/A.json" {
			require.NoFileExists(t, filepath.Join(dir, name))
		}
	}
	_, err = GenerateFromArtifacts(t.Context(), src, common.Address{}, Input{})
	require.ErrorIs(t, err, os.ErrNotExist)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = GenerateFromArtifacts(ctx, src, common.Address{}, Input{})
	require.ErrorIs(t, err, context.Canceled)
}

// Exercise a constructor and a dynamic argument using only the release artifacts.
func TestGenerateFromArtifacts(t *testing.T) {
	if testing.Short() {
		t.Skip("requires Forge and solc")
	}
	dir := t.TempDir()
	source := `// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;
interface Vm {
    function deal(address who, uint256 amount) external;
}
contract L2Genesis {
    struct Input {address recipient; string token;}
    Vm constant vm = Vm(address(uint160(uint256(keccak256("hevm cheat code")))));
    uint256 private initialized = 7;
    function run(Input calldata input) external {
        require(tx.origin == address(0xD00D), "origin");
        require(keccak256(bytes(input.token)) == keccak256("TKN"), "token");
        vm.deal(input.recipient, initialized);
    }
}`
	require.NoError(t, os.Mkdir(filepath.Join(dir, "src"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src/L2Genesis.s.sol"), []byte(source), 0o600))
	client := forge.NewClient(forge.PathBinary())
	client.Wd = dir
	require.NoError(t, client.Build(t.Context(), "--offline"))
	artifacts := foundry.OpenArtifactsDir(filepath.Join(dir, "out"))
	sender := common.HexToAddress("0xd00d")
	input := struct {
		Recipient common.Address
		Token     string
	}{common.Address{3}, "TKN"}
	allocs, err := GenerateFromArtifacts(t.Context(), artifacts.FS, sender, input)
	require.NoError(t, err)
	require.Equal(t, big.NewInt(7), allocs.Accounts[input.Recipient].Balance)
	require.NotContains(t, allocs.Accounts, sender)
	input.Token = "BAD"
	allocs, err = GenerateFromArtifacts(t.Context(), artifacts.FS, sender, input)
	require.ErrorContains(t, err, "token")
	require.Nil(t, allocs)
}
