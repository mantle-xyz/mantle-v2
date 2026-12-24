package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/addresses"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/standard"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
	"github.com/ethereum-optimism/optimism/op-service/testutils/devnet"
)

func TestInitLiveStrategy_OPCMReuseLogicSepolia(t *testing.T) {
	t.Parallel()

	rpcURL := os.Getenv("SEPOLIA_RPC_URL")
	require.NotEmpty(t, rpcURL, "SEPOLIA_RPC_URL must be set")

	lgr := testlog.Logger(t, slog.LevelInfo)
	retryProxy := devnet.NewRetryProxy(lgr, rpcURL)
	require.NoError(t, retryProxy.Start())
	t.Cleanup(func() {
		require.NoError(t, retryProxy.Stop())
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rpcClient, err := rpc.Dial(retryProxy.Endpoint())
	require.NoError(t, err)
	client := ethclient.NewClient(rpcClient)
	defer client.Close()

	l1ChainID := uint64(11155111)
	t.Run("untagged L1 locator", func(t *testing.T) {
		st := &state.State{
			Version: 1,
		}
		require.NoError(t, InitLiveStrategy(
			ctx,
			&Env{
				L1Client: client,
				Logger:   lgr,
			},
			&state.Intent{
				L1ChainID:          l1ChainID,
				L1ContractsLocator: artifacts.MustNewLocatorFromURL("file:///not-a-path"),
				L2ContractsLocator: artifacts.MustNewLocatorFromURL("file:///not-a-path"),
			},
			st,
		))

		// Defining a file locator will always deploy a new superchain and OPCM
		require.Nil(t, st.SuperchainDeployment)
		require.Nil(t, st.ImplementationsDeployment)
	})

	t.Run("embedded L1 locator with standard intent types and standard roles", func(t *testing.T) {
		runTest := func(configType state.IntentType) {
			stdSuperchainRoles, err := state.GetStandardSuperchainRoles(l1ChainID)
			require.NoError(t, err)

			opcmAddr, err := standard.OPCMImplAddressFor(l1ChainID, standard.CurrentTag)
			require.NoError(t, err)

			intent := &state.Intent{
				ConfigType:         configType,
				L1ChainID:          l1ChainID,
				L1ContractsLocator: artifacts.EmbeddedLocator,
				L2ContractsLocator: artifacts.EmbeddedLocator,
				OPCMAddress:        &opcmAddr,
			}
			st := &state.State{
				Version: 1,
			}
			require.NoError(t, InitLiveStrategy(
				ctx,
				&Env{
					L1Client: client,
					Logger:   lgr,
				},
				intent,
				st,
			))

			// An explicit OPCM reuses the existing superchain.
			superCfg, err := standard.SuperchainFor(l1ChainID)
			require.NoError(t, err)
			proxyAdmin, err := standard.SuperchainProxyAdminAddrFor(l1ChainID)
			require.NoError(t, err)

			expDeployment := &addresses.SuperchainContracts{
				SuperchainProxyAdminImpl: proxyAdmin,
				ProtocolVersionsProxy:    superCfg.ProtocolVersionsAddr,
				ProtocolVersionsImpl:     common.HexToAddress("0x37E15e4d6DFFa9e5E320Ee1eC036922E563CB76C"),
				SuperchainConfigProxy:    superCfg.SuperchainConfigAddr,
				SuperchainConfigImpl:     common.HexToAddress("0xb08Cc720F511062537ca78BdB0AE691F04F5a957"),
			}

			// Tagged locator will reuse the existing superchain and OPCM
			require.NotNil(t, st.SuperchainDeployment)
			require.NotNil(t, st.ImplementationsDeployment)
			require.NotNil(t, st.SuperchainRoles)
			require.Equal(t, *expDeployment, *st.SuperchainDeployment)
			require.Equal(t, opcmAddr, st.ImplementationsDeployment.OpcmImpl)
			require.Equal(t, *stdSuperchainRoles, *st.SuperchainRoles)
		}

		runTest(state.IntentTypeStandard)
		runTest(state.IntentTypeStandardOverrides)
	})

	t.Run("tagged L1 locator with standard intent types and modified roles", func(t *testing.T) {
		runTest := func(configType state.IntentType) {
			intent := &state.Intent{
				ConfigType:         configType,
				L1ChainID:          l1ChainID,
				L1ContractsLocator: artifacts.DefaultL1ContractsLocator,
				L2ContractsLocator: artifacts.DefaultL2ContractsLocator,
				SuperchainRoles: &addresses.SuperchainRoles{
					SuperchainGuardian: common.Address{0: 99},
				},
			}
			st := &state.State{
				Version: 1,
			}
			require.NoError(t, InitLiveStrategy(
				ctx,
				&Env{
					L1Client: client,
					Logger:   lgr,
				},
				intent,
				st,
			))

			// Modified roles will cause a new superchain and OPCM to be deployed
			require.Nil(t, st.SuperchainDeployment)
			require.Nil(t, st.ImplementationsDeployment)
		}

		runTest(state.IntentTypeStandard)
		runTest(state.IntentTypeStandardOverrides)
	})

	t.Run("tagged locator with custom intent type", func(t *testing.T) {
		intent := &state.Intent{
			ConfigType:         state.IntentTypeCustom,
			L1ChainID:          l1ChainID,
			L1ContractsLocator: artifacts.DefaultL1ContractsLocator,
			L2ContractsLocator: artifacts.DefaultL2ContractsLocator,
			SuperchainRoles: &addresses.SuperchainRoles{
				SuperchainGuardian: common.Address{0: 99},
			},
		}
		st := &state.State{
			Version: 1,
		}
		require.NoError(t, InitLiveStrategy(
			ctx,
			&Env{
				L1Client: client,
				Logger:   lgr,
			},
			intent,
			st,
		))

		// Custom intent types always deploy a new superchain and OPCM
		require.Nil(t, st.SuperchainDeployment)
		require.Nil(t, st.ImplementationsDeployment)
	})
}

// TestPopulateSuperchainState validates that the ReadSuperchainDeployment script successfully returns data about the
// given Superchain. For testing purposes, we read a pinned block on Sepolia. Pinning
// the block lets us use constant values in the test without worrying about changes on chain. We use values from the SR
// whenever possible, however some (like the Superchain PAO) are not included in the SR and are therefore hardcoded.
func TestPopulateSuperchainState(t *testing.T) {
	t.Parallel()

	rpcURL := os.Getenv("SEPOLIA_RPC_URL")
	require.NotEmpty(t, rpcURL, "SEPOLIA_RPC_URL must be set")

	lgr := testlog.Logger(t, slog.LevelInfo)
	retryProxy := devnet.NewRetryProxy(lgr, rpcURL)
	require.NoError(t, retryProxy.Start())
	t.Cleanup(func() {
		require.NoError(t, retryProxy.Stop())
	})

	rpcClient, err := rpc.Dial(retryProxy.Endpoint())
	require.NoError(t, err)

	defer rpcClient.Close()
	l1Versions, err := standard.L1VersionsFor(11155111)
	require.NoError(t, err)
	superchain, err := standard.SuperchainFor(11155111)
	require.NoError(t, err)
	opcmAddr := l1Versions["op-contracts/v2.0.0-rc.1"].OPContractsManager.Address
	dep, roles, err := PopulateSuperchainState(t.Context(), ethclient.NewClient(rpcClient), common.Address(*opcmAddr), big.NewInt(8227159))
	require.NoError(t, err)
	require.Equal(t, addresses.SuperchainContracts{
		SuperchainProxyAdminImpl: common.HexToAddress("0x189aBAAaa82DfC015A588A7dbaD6F13b1D3485Bc"),
		SuperchainConfigProxy:    superchain.SuperchainConfigAddr,
		SuperchainConfigImpl:     common.HexToAddress("0x4da82a327773965b8d4D85Fa3dB8249b387458E7"),
		ProtocolVersionsProxy:    superchain.ProtocolVersionsAddr,
		ProtocolVersionsImpl:     common.HexToAddress("0x37E15e4d6DFFa9e5E320Ee1eC036922E563CB76C"),
	}, *dep)
	require.Equal(t, addresses.SuperchainRoles{
		SuperchainProxyAdminOwner: common.HexToAddress("0x1Eb2fFc903729a0F03966B917003800b145F56E2"),
		ProtocolVersionsOwner:     common.HexToAddress("0xfd1D2e729aE8eEe2E146c033bf4400fE75284301"),
		SuperchainGuardian:        common.HexToAddress("0x7a50f00e8D05b95F98fE38d8BeE366a7324dCf7E"),
	}, *roles)
}

// superchainRPC serves the legacy OPCM getters at a single L1 snapshot.
type superchainRPC struct {
	header *types.Header
}

func (r superchainRPC) GetBlockByNumber(n rpc.BlockNumber, full bool) (*types.Header, error) {
	if full || (n != rpc.LatestBlockNumber && n != rpc.BlockNumber(r.header.Number.Int64())) {
		return nil, fmt.Errorf("unexpected header request %s", n)
	}
	return r.header, nil
}
func (r superchainRPC) Call(msg struct {
	From, To common.Address
	Input    hexutil.Bytes
}, block rpc.BlockNumberOrHash) (hexutil.Bytes, error) {
	if msg.From != (common.Address{}) || block.BlockHash == nil || *block.BlockHash != r.header.Hash() {
		return nil, fmt.Errorf("unexpected caller or block")
	}
	for _, call := range []struct {
		to     byte
		method string
		result byte
	}{
		{1, "superchainConfig()", 2}, {1, "protocolVersions()", 3},
		{2, "admin()", 4}, {2, "implementation()", 5}, {3, "implementation()", 6},
		{2, "guardian()", 7}, {4, "owner()", 8}, {3, "owner()", 9},
	} {
		if msg.To == (common.Address{call.to}) && bytes.Equal(msg.Input, crypto.Keccak256([]byte(call.method))[:4]) {
			return common.LeftPadBytes(common.Address{call.result}.Bytes(), 32), nil
		}
	}
	return nil, fmt.Errorf("unexpected call to %s", msg.To)
}

func TestPopulateSuperchainStateAtHash(t *testing.T) {
	server := rpc.NewServer()
	defer server.Stop()
	number := big.NewInt(137)
	require.NoError(t, server.RegisterName("eth", superchainRPC{&types.Header{Number: number, Difficulty: big.NewInt(0)}}))
	client := ethclient.NewClient(rpc.DialInProc(server))
	defer client.Close()
	for _, n := range []*big.Int{nil, number} {
		dep, roles, err := PopulateSuperchainState(t.Context(), client, common.Address{1}, n)
		require.NoError(t, err)
		require.Equal(t, addresses.SuperchainContracts{
			SuperchainConfigProxy: common.Address{2}, ProtocolVersionsProxy: common.Address{3},
			SuperchainProxyAdminImpl: common.Address{4}, SuperchainConfigImpl: common.Address{5}, ProtocolVersionsImpl: common.Address{6},
		}, *dep)
		require.Equal(t, addresses.SuperchainRoles{
			SuperchainGuardian: common.Address{7}, SuperchainProxyAdminOwner: common.Address{8}, ProtocolVersionsOwner: common.Address{9},
		}, *roles)
	}
	dep, roles, err := PopulateSuperchainState(t.Context(), client, common.Address{10}, nil)
	require.ErrorContains(t, err, "superchainConfig")
	require.Nil(t, dep)
	require.Nil(t, roles)
}
