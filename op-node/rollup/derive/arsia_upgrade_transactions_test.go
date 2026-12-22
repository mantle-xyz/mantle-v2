package derive

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-core/predeploys"
	optypes "github.com/ethereum-optimism/optimism/op-core/types"
)

func TestArsiaSourcesMatchSpec(t *testing.T) {
	for _, test := range []struct {
		source       UpgradeDepositSource
		expectedHash string
	}{
		{
			source:       deployArsiaL1BlockSource,
			expectedHash: "0x343f879c393b73e52e8c1ecb51a38c7165faf06e25c482ff5f82333e5ae295e6",
		},
		{
			source:       deployArsiaGasPriceOracleSource,
			expectedHash: "0xfe44184ad58b4cb10db4f9b9aa8aeaec19b2e51d8028bb1ee771cbdd4c1cb5da",
		},
		{
			source:       deployArsiaOperatorFeeVaultSource,
			expectedHash: "0x94ed52865378938e134cc7a90a565d9010f78e08b26363edad62f6da9031ebb8",
		},
		{
			source:       updateArsiaL1BlockProxySource,
			expectedHash: "0xe353e514c6c2b30b8bba0a78a53aefc37b13a96ea3f21c29d0eed7acc3e17ad2",
		},
		{
			source:       updateArsiaGasPriceOracleProxySource,
			expectedHash: "0x1384418a52a30b6f0c234383ea19f93f3d18923c09dc1a685add20cde372b287",
		},
		{
			source:       updateArsiaOperatorFeeVaultProxySource,
			expectedHash: "0x46891cf0872389e54606b9c91fd701d29e6843e13b3f0e03dc15fc687bdac358",
		},
		{
			source:       enableArsiaSource,
			expectedHash: "0x04bcc18c47051eb12de7428483c4c5c385be859adaba4f6f73bd596971bbad84",
		},
	} {
		require.Equal(t, common.HexToHash(test.expectedHash), test.source.SourceHash(),
			"SourceHash mismatch for %s", test.source.Intent)
	}
}

func toDepositTxn(t *testing.T, data hexutil.Bytes) (common.Address, *optypes.DepositTx) {
	t.Helper()
	txn, err := optypes.UnmarshalDepositTx(data)
	require.NoError(t, err)
	require.False(t, txn.IsSystemTransaction)
	return txn.From, txn
}

func TestArsiaNetworkTransactions(t *testing.T) {
	upgradeTxns, err := MantleArsiaNetworkUpgradeTransactions()
	require.NoError(t, err)
	require.Len(t, upgradeTxns, 7, "Arsia upgrade should have 7 transactions")

	// Test 1: Deploy L1Block implementation
	deployL1BlockSender, deployL1Block := toDepositTxn(t, upgradeTxns[0])
	require.Equal(t, deployL1BlockSender, L1BlockArsiaDeployerAddress,
		"L1Block deployer should be 0x4250...0000")
	require.Equal(t, common.HexToAddress("0x4250000000000000000000000000000000000000"), deployL1BlockSender,
		"L1Block deployer address verification")
	require.Equal(t, deployArsiaL1BlockSource.SourceHash(), deployL1Block.SourceHash,
		"L1Block source hash should match")
	require.Nil(t, deployL1Block.To, "L1Block deployment should have nil To (contract creation)")
	require.Equal(t, l1BlockArsiaDeploymentBytecode, deployL1Block.Data,
		"L1Block deployment bytecode should match")

	// Test 2: Deploy GasPriceOracle implementation
	deployGasPriceOracleSender, deployGasPriceOracle := toDepositTxn(t, upgradeTxns[1])
	require.Equal(t, deployGasPriceOracleSender, GasPriceOracleArsiaDeployerAddress,
		"GasPriceOracle deployer should be 0x4250...0001")
	require.Equal(t, common.HexToAddress("0x4250000000000000000000000000000000000001"), deployGasPriceOracleSender,
		"GasPriceOracle deployer address verification")
	require.Equal(t, deployArsiaGasPriceOracleSource.SourceHash(), deployGasPriceOracle.SourceHash,
		"GasPriceOracle source hash should match")
	require.Nil(t, deployGasPriceOracle.To, "GasPriceOracle deployment should have nil To (contract creation)")
	require.Equal(t, gasPriceOracleArsiaDeploymentBytecode, deployGasPriceOracle.Data,
		"GasPriceOracle deployment bytecode should match")

	// Test 3: Deploy OperatorFeeVault implementation
	deployOperatorFeeVaultSender, deployOperatorFeeVault := toDepositTxn(t, upgradeTxns[2])
	require.Equal(t, deployOperatorFeeVaultSender, OperatorFeeVaultArsiaDeployerAddress,
		"OperatorFeeVault deployer should be 0x4250...0002")
	require.Equal(t, common.HexToAddress("0x4250000000000000000000000000000000000002"), deployOperatorFeeVaultSender,
		"OperatorFeeVault deployer address verification")
	require.Equal(t, deployArsiaOperatorFeeVaultSource.SourceHash(), deployOperatorFeeVault.SourceHash,
		"OperatorFeeVault source hash should match")
	require.Nil(t, deployOperatorFeeVault.To, "OperatorFeeVault deployment should have nil To (contract creation)")
	require.Equal(t, operatorFeeVaultArsiaDeploymentByteCode, deployOperatorFeeVault.Data,
		"OperatorFeeVault deployment bytecode should match")

	// Test 4: Update L1Block proxy
	updateL1BlockProxySender, updateL1BlockProxy := toDepositTxn(t, upgradeTxns[3])
	require.Equal(t, updateL1BlockProxySender, common.Address{},
		"L1Block proxy update should be from zero address (proxy admin)")
	require.Equal(t, updateArsiaL1BlockProxySource.SourceHash(), updateL1BlockProxy.SourceHash,
		"L1Block proxy update source hash should match")
	require.NotNil(t, updateL1BlockProxy.To, "L1Block proxy update should have non-nil To")
	require.Equal(t, predeploys.L1BlockAddr, *updateL1BlockProxy.To,
		"L1Block proxy update should target L1Block predeploy address")
	require.Equal(t, common.HexToAddress("0x4200000000000000000000000000000000000015"), *updateL1BlockProxy.To,
		"L1Block predeploy address verification")

	// Verify upgradeTo calldata format: 0x3659cfe6 + padded address
	require.Equal(t, 4+32, len(updateL1BlockProxy.Data),
		"L1Block proxy update calldata should be 36 bytes (4 byte selector + 32 byte address)")
	require.Equal(t, common.FromHex("0x3659cfe6"), updateL1BlockProxy.Data[:4],
		"L1Block proxy update should call upgradeTo(address)")

	// Verify the new implementation address in calldata matches computed address
	expectedL1BlockAddr := arsiaL1BlockAddress
	calldataAddr := common.BytesToAddress(updateL1BlockProxy.Data[4:])
	require.Equal(t, expectedL1BlockAddr, calldataAddr,
		"L1Block proxy update should point to new implementation address")

	// Test 5: Update GasPriceOracle proxy
	updateGasPriceOracleSender, updateGasPriceOracle := toDepositTxn(t, upgradeTxns[4])
	require.Equal(t, updateGasPriceOracleSender, common.Address{},
		"GasPriceOracle proxy update should be from zero address (proxy admin)")
	require.Equal(t, updateArsiaGasPriceOracleProxySource.SourceHash(), updateGasPriceOracle.SourceHash,
		"GasPriceOracle proxy update source hash should match")
	require.NotNil(t, updateGasPriceOracle.To, "GasPriceOracle proxy update should have non-nil To")
	require.Equal(t, predeploys.GasPriceOracleAddr, *updateGasPriceOracle.To,
		"GasPriceOracle proxy update should target GasPriceOracle predeploy address")
	require.Equal(t, common.HexToAddress("0x420000000000000000000000000000000000000F"), *updateGasPriceOracle.To,
		"GasPriceOracle predeploy address verification")

	// Verify upgradeTo calldata format
	require.Equal(t, 4+32, len(updateGasPriceOracle.Data),
		"GasPriceOracle proxy update calldata should be 36 bytes")
	require.Equal(t, common.FromHex("0x3659cfe6"), updateGasPriceOracle.Data[:4],
		"GasPriceOracle proxy update should call upgradeTo(address)")

	// Verify the new implementation address in calldata
	expectedGPOAddr := arsiaGasPriceOracleAddress
	calldataGPOAddr := common.BytesToAddress(updateGasPriceOracle.Data[4:])
	require.Equal(t, expectedGPOAddr, calldataGPOAddr,
		"GasPriceOracle proxy update should point to new implementation address")

	// Test 6: Update OperatorFeeVault proxy
	updateOperatorFeeVaultSender, updateOperatorFeeVault := toDepositTxn(t, upgradeTxns[5])
	require.Equal(t, updateOperatorFeeVaultSender, common.Address{},
		"OperatorFeeVault proxy update should be from zero address (proxy admin)")
	require.Equal(t, updateArsiaOperatorFeeVaultProxySource.SourceHash(), updateOperatorFeeVault.SourceHash,
		"OperatorFeeVault proxy update source hash should match")
	require.NotNil(t, updateOperatorFeeVault.To, "OperatorFeeVault proxy update should have non-nil To")
	require.Equal(t, predeploys.OperatorFeeVaultAddr, *updateOperatorFeeVault.To,
		"OperatorFeeVault proxy update should target OperatorFeeVault predeploy address")
	require.Equal(t, common.HexToAddress("0x420000000000000000000000000000000000001b"), *updateOperatorFeeVault.To,
		"OperatorFeeVault predeploy address verification")

	// Verify upgradeTo calldata format
	require.Equal(t, 4+32, len(updateOperatorFeeVault.Data),
		"OperatorFeeVault proxy update calldata should be 36 bytes")
	require.Equal(t, common.FromHex("0x3659cfe6"), updateOperatorFeeVault.Data[:4],
		"OperatorFeeVault proxy update should call upgradeTo(address)")

	// Verify the new implementation address in calldata

	expectedOperatorFeeVaultAddr := arsiaOperatorFeeVaultAddress
	calldataOperatorFeeVaultAddr := common.BytesToAddress(updateOperatorFeeVault.Data[4:])
	require.Equal(t, expectedOperatorFeeVaultAddr, calldataOperatorFeeVaultAddr,
		"OperatorFeeVault proxy update should point to new implementation address")

	// Test 7: Enable Arsia in GasPriceOracle
	enableArsiaSender, enableArsia := toDepositTxn(t, upgradeTxns[6])
	require.Equal(t, enableArsiaSender, L1InfoDepositerAddress,
		"Enable Arsia should be from L1InfoDepositer address")
	require.Equal(t, common.HexToAddress("0xDeaDDEaDDeAdDeAdDEAdDEaddeAddEAdDEAd0001"), enableArsiaSender,
		"L1InfoDepositer address verification")
	require.Equal(t, enableArsiaSource.SourceHash(), enableArsia.SourceHash,
		"Enable Arsia source hash should match")
	require.NotNil(t, enableArsia.To, "Enable Arsia should have non-nil To")
	require.Equal(t, predeploys.GasPriceOracleAddr, *enableArsia.To,
		"Enable Arsia should target GasPriceOracle predeploy address")
	require.Equal(t, common.HexToAddress("0x420000000000000000000000000000000000000F"), *enableArsia.To,
		"Enable Arsia target address verification")
	require.Equal(t, enableArsiaInput, enableArsia.Data,
		"Enable Arsia should call setArsia()")
	require.Equal(t, 4, len(enableArsia.Data),
		"Enable Arsia calldata should be 4 bytes (function selector only)")
}

func TestArsiaDeployerAddresses(t *testing.T) {
	// Verify deployer addresses are correctly set
	require.Equal(t, common.HexToAddress("0x4250000000000000000000000000000000000000"),
		L1BlockArsiaDeployerAddress,
		"L1Block Arsia deployer address should be 0x4250...0000")

	require.Equal(t, common.HexToAddress("0x4250000000000000000000000000000000000001"),
		GasPriceOracleArsiaDeployerAddress,
		"GasPriceOracle Arsia deployer address should be 0x4250...0001")

	// Verify deployer addresses are sequential
	l1BlockLastByte := L1BlockArsiaDeployerAddress.Bytes()[19]
	gpoLastByte := GasPriceOracleArsiaDeployerAddress.Bytes()[19]
	require.Equal(t, l1BlockLastByte+1, gpoLastByte,
		"GasPriceOracle deployer should be one after L1Block deployer")
}

func TestArsiaSetArsiaFunctionSelector(t *testing.T) {
	// Verify setArsia() function selector is correctly computed
	require.Equal(t, 4, len(enableArsiaInput),
		"Function selector should be 4 bytes")

	// The actual selector is computed at init time by crypto.Keccak256("setArsia()")[:4]
	// Expected: keccak256("setArsia()")[0:4]
	expectedSelector := crypto.Keccak256([]byte("setArsia()"))[:4]
	require.Equal(t, expectedSelector, []byte(enableArsiaInput),
		"setArsia() selector should match keccak256 hash")

	t.Logf("setArsia() selector: 0x%x", enableArsiaInput)
}

func TestArsiaUpgradeTransactionOrder(t *testing.T) {
	// Verify the upgrade transaction order is correct
	// This is critical for the upgrade to work properly

	upgradeTxns, err := MantleArsiaNetworkUpgradeTransactions()
	require.NoError(t, err)

	require.Len(t, upgradeTxns, 7)
	// The three deployments must precede the proxy upgrades and activation.
	for i, raw := range upgradeTxns {
		_, tx := toDepositTxn(t, raw)
		if i < 3 {
			require.Nil(t, tx.To, "expected deployment at %d", i)
		} else {
			require.NotNil(t, tx.To, "expected contract call at %d", i)
		}
	}

}

func TestArsiaComputedAddresses(t *testing.T) {
	// Verify that the computed addresses match what CREATE will generate
	// This is critical - if these don't match, the upgrade will fail

	// L1Block implementation address
	computedL1BlockAddr := crypto.CreateAddress(L1BlockArsiaDeployerAddress, 0)
	require.Equal(t, arsiaL1BlockAddress, computedL1BlockAddr,
		"Computed L1Block address should match arsiaL1BlockAddress")
	t.Logf("L1Block implementation will be deployed at: %s", computedL1BlockAddr.Hex())

	// GasPriceOracle implementation address
	computedGPOAddr := crypto.CreateAddress(GasPriceOracleArsiaDeployerAddress, 0)
	require.Equal(t, arsiaGasPriceOracleAddress, computedGPOAddr,
		"Computed GasPriceOracle address should match arsiaGasPriceOracleAddress")
	t.Logf("GasPriceOracle implementation will be deployed at: %s", computedGPOAddr.Hex())

	// OperatorFeeVault implementation address
	computedOperatorFeeVaultAddr := crypto.CreateAddress(OperatorFeeVaultArsiaDeployerAddress, 0)
	require.Equal(t, arsiaOperatorFeeVaultAddress, computedOperatorFeeVaultAddr,
		"Computed OperatorFeeVault address should match arsiaOperatorFeeVaultAddress")
	t.Logf("OperatorFeeVault implementation will be deployed at: %s", computedOperatorFeeVaultAddr.Hex())
}
