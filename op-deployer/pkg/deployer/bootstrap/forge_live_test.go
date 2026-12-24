package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	"github.com/ethereum-optimism/optimism/op-service/testutils/devnet"
)

// Use a minimal built project with the Superchain ABI. The Mantle release
// does not ship the OP Superchain contracts.
func TestForgeLiveBootstrap(t *testing.T) {
	if testing.Short() {
		t.Skip("requires forge and anvil")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "src"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "DeploySuperchain.s.sol"), []byte(superchainFixture), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "foundry.toml"), []byte("[profile.default]\nout = 'forge-artifacts'\n"), 0600))
	build, err := forge.NewStandardClient(dir)
	require.NoError(t, err)
	require.NoError(t, build.Build(ctx, "--offline"))
	loc, err := artifacts.NewLocatorFromURL("file://" + filepath.Join(dir, "forge-artifacts"))
	require.NoError(t, err)

	logger := log.New()
	url, client := devnet.DefaultAnvilRPC(t, logger)
	defer client.Close()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	require.NoError(t, client.Client().CallContext(ctx, nil, "anvil_setBalance", from, "0x56bc75e2d63100000"))
	t.Setenv("PRIVATE_KEY", "must not reach the script")
	cfg := SuperchainConfig{
		Logger: logger, CacheDir: t.TempDir(), PrivateKey: hexutil.Encode(crypto.FromECDSA(key)), L1RPCUrl: url, ArtifactsLocator: loc,
		Guardian: from, SuperchainProxyAdminOwner: common.Address{1}, ProtocolVersionsOwner: common.Address{2},
	}
	// First deploy a contract, then repeat against its new address. The
	// second invocation sees the prior receipt and produces an empty list.
	for i := 0; i < 2; i++ {
		out, err := Superchain(ctx, cfg)
		require.NoError(t, err)
		require.Equal(t, crypto.CreateAddress(from, 0), out.SuperchainProxyAdmin)
		code, err := client.CodeAt(ctx, out.SuperchainProxyAdmin, nil)
		require.NoError(t, err)
		require.NotEmpty(t, code)
		nonce, err := client.NonceAt(ctx, from, nil)
		require.NoError(t, err)
		require.Equal(t, uint64(1), nonce)
		cfg.SuperchainProxyAdminOwner = out.SuperchainProxyAdmin
	}
}

const superchainFixture = `// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;

interface Vm {
    function broadcast(address sender) external;
    function envOr(string calldata key, string calldata fallbackValue) external view returns (string memory);
}
contract Admin {}
contract DeploySuperchain {
    struct Input {
        address guardian;
        address protocolVersionsOwner;
        address superchainProxyAdminOwner;
        bool paused;
        bytes32 recommendedProtocolVersion;
        bytes32 requiredProtocolVersion;
    }
    struct Output {
        address protocolVersionsImpl;
        address protocolVersionsProxy;
        address superchainConfigImpl;
        address superchainConfigProxy;
        address superchainProxyAdmin;
    }
    function runWithBytes(bytes memory data) external returns (bytes memory) {
        return abi.encode(run(abi.decode(data, (Input))));
    }
    function run(Input memory input) public returns (Output memory out) {
        Vm vm = Vm(address(uint160(uint256(keccak256("hevm cheat code")))));
        require(bytes(vm.envOr("PRIVATE_KEY", "")).length == 0);
        require(input.guardian == msg.sender);
        out.superchainProxyAdmin = input.superchainProxyAdminOwner;
        if (out.superchainProxyAdmin.code.length == 0) {
            vm.broadcast(msg.sender);
            out.superchainProxyAdmin = address(new Admin());
        }
    }
}`
