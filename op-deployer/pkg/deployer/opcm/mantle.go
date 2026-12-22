package opcm

import (
	"fmt"
	"math/big"
	"reflect"

	"github.com/ethereum/go-ethereum/common"

	"github.com/ethereum-optimism/optimism/op-chain-ops/genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
)

// MantleDeployProxiesInput matches the Input struct from DeployProxies.s.sol
type MantleDeployProxiesInput struct{}

// MantleDeployProxiesOutput matches the Output struct from DeployProxies.s.sol
type MantleDeployProxiesOutput struct {
	AddressManager                    common.Address
	ProxyAdmin                        common.Address
	L1StandardBridgeProxy             common.Address
	L2OutputOracleProxy               common.Address
	L1CrossDomainMessengerProxy       common.Address
	OptimismPortalProxy               common.Address
	OptimismMintableERC20FactoryProxy common.Address
	L1ERC721BridgeProxy               common.Address
	SystemConfigProxy                 common.Address
}

type MantleDeployProxiesScript forge.ForgeScript

func RunMantleDeployProxiesScript(s MantleDeployProxiesScript) (MantleDeployProxiesOutput, error) {
	packed, err := s.ABI().Pack("run")
	if err != nil {
		return MantleDeployProxiesOutput{}, err
	}
	result, err := s.Call(packed)
	if err != nil {
		return MantleDeployProxiesOutput{}, err
	}

	// We then decode the raw output to an anonymous struct
	unpacked, err := s.ABI().Unpack("run", result)
	if err != nil {
		return MantleDeployProxiesOutput{}, err
	}

	if len(unpacked) != 1 {
		return MantleDeployProxiesOutput{}, fmt.Errorf("expected one DeployProxies output, got %d", len(unpacked))
	}
	out := reflect.ValueOf(unpacked[0])
	typ := reflect.TypeFor[MantleDeployProxiesOutput]()
	if !out.CanConvert(typ) {
		return MantleDeployProxiesOutput{}, fmt.Errorf("incompatible DeployProxies output: %s", out.Type())
	}
	return out.Convert(typ).Interface().(MantleDeployProxiesOutput), nil
}

type ResourceConfig struct {
	MaxResourceLimit            uint32
	ElasticityMultiplier        uint8
	BaseFeeMaxChangeDenominator uint8
	MinimumBaseFee              uint32
	SystemTxMaxGas              uint32
	MaximumBaseFee              *big.Int
}

func DecodeResourceConfig() ResourceConfig {
	return ResourceConfig{
		MaxResourceLimit:            genesis.MaxResourceLimit,
		ElasticityMultiplier:        genesis.ElasticityMultiplier,
		BaseFeeMaxChangeDenominator: genesis.BaseFeeMaxChangeDenominator,
		MinimumBaseFee:              genesis.MinimumBaseFee,
		SystemTxMaxGas:              genesis.SystemTxMaxGas,
		MaximumBaseFee:              genesis.MaximumBaseFee,
	}
}

// MantleDeployImplementationsInput matches the Input struct from DeployImplementations.s.sol
type MantleDeployImplementationsInput struct {
	SystemConfigOwner                       common.Address
	SystemConfigBatcherHash                 common.Hash
	SystemConfigGasLimit                    uint64
	SystemConfigBaseFee                     *big.Int
	SystemConfigUnsafeBlockSigner           common.Address
	SystemConfigConfig                      ResourceConfig
	SystemConfigBasefeeScalar               uint32
	SystemConfigBlobbasefeeScalar           uint32
	OptimismPortal                          common.Address
	L1MNT                                   common.Address
	L1CrossDomainMessenger                  common.Address
	L2OutputOracle                          common.Address
	SystemConfig                            common.Address
	L1StandardBridge                        common.Address
	L1ERC721BridgeOtherBridge               common.Address
	L2OutputOracleSubmissionInterval        *big.Int
	L2OutputOracleL2BlockTime               *big.Int
	L2OutputOracleStartingBlockNumber       *big.Int
	L2OutputOracleStartingTimestamp         *big.Int
	L2OutputOracleProposer                  common.Address
	L2OutputOracleChallenger                common.Address
	L2OutputOracleFinalizationPeriodSeconds *big.Int
	OptimismPortalGuardian                  common.Address
	OptimismPortalPaused                    bool
}

// MantleDeployImplementationsOutput matches the Output struct from DeployImplementations.s.sol
type MantleDeployImplementationsOutput struct {
	OptimismPortalImpl               common.Address
	SystemConfigImpl                 common.Address
	L1CrossDomainMessengerImpl       common.Address
	L1ERC721BridgeImpl               common.Address
	L1StandardBridgeImpl             common.Address
	OptimismMintableERC20FactoryImpl common.Address
	L2OutputOracleImpl               common.Address
}

type MantleDeployImplementationsScript forge.DeployScriptWithOutput[MantleDeployImplementationsInput, MantleDeployImplementationsOutput]

// MantleDeployOPChainInput matches the Input struct from DeployOPChain.s.sol
type MantleDeployOPChainInput struct {
	ProxyAdmin                        common.Address
	OptimismPortalImpl                common.Address
	OptimismPortalProxy               common.Address
	SystemConfigImpl                  common.Address
	SystemConfigProxy                 common.Address
	L1CrossDomainMessengerImpl        common.Address
	L1CrossDomainMessengerProxy       common.Address
	L1ERC721BridgeImpl                common.Address
	L1ERC721BridgeProxy               common.Address
	L1StandardBridgeImpl              common.Address
	L1StandardBridgeProxy             common.Address
	OptimismMintableERC20FactoryImpl  common.Address
	OptimismMintableERC20FactoryProxy common.Address
	L2OutputOracleImpl                common.Address
	L2OutputOracleProxy               common.Address
	FinalSystemOwner                  common.Address
	SystemConfigOwner                 common.Address
	BasefeeScalar                     uint32
	BlobbasefeeScalar                 uint32
	BatchSenderAddress                common.Address
	L2GenesisBlockGasLimit            uint64
	L2GenesisBlockBaseFeePerGas       *big.Int
	P2pSequencerAddress               common.Address
	L2OutputOracleStartingBlockNumber *big.Int
	L2OutputOracleStartingTimestamp   *big.Int
}

type MantleDeployOPChainScript forge.DeployScriptWithoutOutput[MantleDeployOPChainInput]

// MantleScripts contains all the deployment scripts for ease of passing them around
type MantleScripts struct {
	DeployProxies         MantleDeployProxiesScript
	DeployImplementations MantleDeployImplementationsScript
	DeployOPChain         MantleDeployOPChainScript
	SetPreinstalls        func() error
}
