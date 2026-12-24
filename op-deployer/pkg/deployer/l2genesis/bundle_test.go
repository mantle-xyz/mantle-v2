package l2genesis

import (
	"context"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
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

func TestProjectRequired(t *testing.T) {
	dir := t.TempDir()
	fs := foundry.OpenArtifactsDir(filepath.Join(dir, "forge-artifacts")).FS
	_, err := forge.NewProjectClient(t.Context(), fs)
	require.ErrorContains(t, err, "foundry.toml")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "foundry.toml"), []byte("[profile.default]\nout = 'forge-artifacts'\n"), 0600))

	_, err = forge.NewProjectClient(t.Context(), fs)
	require.ErrorContains(t, err, "solidity-files-cache.json")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = GenerateFromArtifacts(ctx, fs, common.Address{}, big.NewInt(900), Input{})
	require.ErrorIs(t, err, context.Canceled)
}

func TestNativeEntrypoint(t *testing.T) {
	const legacy = `{"type":"function","name":"runWithBytes","inputs":[{"type":"bytes"},{"type":"address"}],"outputs":[{"type":"bytes"}]}`
	const native = `{"type":"function","name":"runWithBytes","inputs":[{"type":"bytes"}],"outputs":[{"type":"bytes"}]}`
	for _, methods := range []string{legacy, native, legacy + "," + native, native + "," + legacy} {
		contract, err := abi.JSON(strings.NewReader("[" + methods + "]"))
		require.NoError(t, err)
		err = forge.CheckEntrypoint("DeployImplementations", contract)
		if methods == legacy {
			require.ErrorContains(t, err, "runWithBytes(bytes)")
		} else {
			require.NoError(t, err)
		}
	}
}

func TestCheckoutRejectsBrokenArchive(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "op-deployer", "pkg", "deployer", "artifacts", "forge-artifacts")
	require.NoError(t, os.MkdirAll(dir, 0700))
	_, err := generateFromCheckout(t.Context(), log.New(), root, common.Address{}, Input{})
	require.ErrorContains(t, err, "missing L2Genesis artifact")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "artifacts.tzst"), []byte("incomplete"), 0600))
	_, err = generateFromCheckout(t.Context(), log.New(), root, common.Address{}, Input{})
	require.ErrorContains(t, err, "artifacts.tzst")
}
