package pipeline

import (
	"context"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-chain-ops/genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/l2genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/opcm"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/standard"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
	"github.com/ethereum-optimism/optimism/op-service/jsonutil"
)

type l2GenesisOverrides struct {
	FundDevAccounts                          bool                      `json:"fundDevAccounts"`
	BaseFeeVaultMinimumWithdrawalAmount      *hexutil.Big              `json:"baseFeeVaultMinimumWithdrawalAmount"`
	L1FeeVaultMinimumWithdrawalAmount        *hexutil.Big              `json:"l1FeeVaultMinimumWithdrawalAmount"`
	SequencerFeeVaultMinimumWithdrawalAmount *hexutil.Big              `json:"sequencerFeeVaultMinimumWithdrawalAmount"`
	OperatorFeeVaultMinimumWithdrawalAmount  *hexutil.Big              `json:"operatorFeeVaultMinimumWithdrawalAmount"`
	BaseFeeVaultWithdrawalNetwork            genesis.WithdrawalNetwork `json:"baseFeeVaultWithdrawalNetwork"`
	L1FeeVaultWithdrawalNetwork              genesis.WithdrawalNetwork `json:"l1FeeVaultWithdrawalNetwork"`
	SequencerFeeVaultWithdrawalNetwork       genesis.WithdrawalNetwork `json:"sequencerFeeVaultWithdrawalNetwork"`
	OperatorFeeVaultWithdrawalNetwork        genesis.WithdrawalNetwork `json:"operatorFeeVaultWithdrawalNetwork"`
	EnableGovernance                         bool                      `json:"enableGovernance"`
	GovernanceTokenOwner                     common.Address            `json:"governanceTokenOwner"`
}

type cgtConfig struct {
	UseCustomGasToken          bool
	GasPayingTokenName         string
	GasPayingTokenSymbol       string
	NativeAssetLiquidityAmount *big.Int
	LiquidityControllerOwner   common.Address
}

// PreflightL2Genesis checks every pending chain before the first L1 stage.
// A completed chain does not need its original L2 project to resume.
func PreflightL2Genesis(ctx context.Context, intent *state.Intent, bundle ArtifactsBundle, st *state.State, mantle bool) error {
	for _, chain := range intent.Chains {
		existing, err := st.Chain(chain.ID)
		if err != nil {
			// New chains do not have proxy addresses until L1 deployment.
			existing = &state.ChainState{ID: chain.ID}
		} else if !shouldGenerateL2Genesis(existing) {
			continue
		}
		var input any
		if mantle {
			input, err = mantleL2GenesisInput(intent, chain, existing)
		} else {
			input, err = l2GenesisInput(intent, chain, existing)
		}
		if err == nil {
			err = l2genesis.Preflight(ctx, bundle.L2, chain.ID.Big(), input)
		}
		if err != nil {
			return fmt.Errorf("preflight L2 genesis for chain %s: %w", chain.ID.Big(), err)
		}
	}
	return nil
}

func GenerateL2Genesis(ctx context.Context, pEnv *Env, intent *state.Intent, bundle ArtifactsBundle, st *state.State, chainID common.Hash) error {
	lgr := pEnv.Logger.New("stage", "generate-l2-genesis")

	thisIntent, err := intent.Chain(chainID)
	if err != nil {
		return fmt.Errorf("failed to get chain intent: %w", err)
	}

	thisChainState, err := st.Chain(chainID)
	if err != nil {
		return fmt.Errorf("failed to get chain state: %w", err)
	}

	if !shouldGenerateL2Genesis(thisChainState) {
		lgr.Info("L2 genesis generation not needed")
		return nil
	}

	lgr.Info("generating L2 genesis", "id", chainID.Hex())

	input, err := l2GenesisInput(intent, thisIntent, thisChainState)
	if err != nil {
		return err
	}
	dump, err := l2genesis.GenerateFromArtifacts(ctx, bundle.L2, pEnv.Deployer, input.L2ChainID, input)
	if err != nil {
		return fmt.Errorf("generate L2 genesis with Forge: %w", err)
	}

	thisChainState.Allocs = &state.GzipData[foundry.ForgeAllocs]{
		Data: dump,
	}

	return nil
}

func l2GenesisInput(intent *state.Intent, thisIntent *state.ChainIntent, thisChainState *state.ChainState) (opcm.L2GenesisInput, error) {
	overrides, schedule, err := calculateL2GenesisOverrides(intent, thisIntent)
	if err != nil {
		return opcm.L2GenesisInput{}, fmt.Errorf("failed to calculate L2 genesis overrides: %w", err)
	}

	if err := schedule.Check(log.Root()); err != nil {
		return opcm.L2GenesisInput{}, fmt.Errorf("invalid OP fork schedule: %w", err)
	}

	cgt := buildCGTConfig(thisIntent)

	return opcm.L2GenesisInput{
		L1ChainID:                                new(big.Int).SetUint64(intent.L1ChainID),
		L2ChainID:                                thisIntent.ID.Big(),
		L1CrossDomainMessengerProxy:              thisChainState.L1CrossDomainMessengerProxy,
		L1StandardBridgeProxy:                    thisChainState.L1StandardBridgeProxy,
		L1ERC721BridgeProxy:                      thisChainState.L1Erc721BridgeProxy,
		OpChainProxyAdminOwner:                   thisIntent.Roles.L2ProxyAdminOwner,
		BaseFeeVaultWithdrawalNetwork:            wdNetworkToBig(overrides.BaseFeeVaultWithdrawalNetwork),
		L1FeeVaultWithdrawalNetwork:              wdNetworkToBig(overrides.L1FeeVaultWithdrawalNetwork),
		SequencerFeeVaultWithdrawalNetwork:       wdNetworkToBig(overrides.SequencerFeeVaultWithdrawalNetwork),
		OperatorFeeVaultWithdrawalNetwork:        wdNetworkToBig(overrides.OperatorFeeVaultWithdrawalNetwork),
		SequencerFeeVaultMinimumWithdrawalAmount: overrides.SequencerFeeVaultMinimumWithdrawalAmount.ToInt(),
		BaseFeeVaultMinimumWithdrawalAmount:      overrides.BaseFeeVaultMinimumWithdrawalAmount.ToInt(),
		L1FeeVaultMinimumWithdrawalAmount:        overrides.L1FeeVaultMinimumWithdrawalAmount.ToInt(),
		OperatorFeeVaultMinimumWithdrawalAmount:  overrides.OperatorFeeVaultMinimumWithdrawalAmount.ToInt(),
		BaseFeeVaultRecipient:                    thisIntent.BaseFeeVaultRecipient,
		L1FeeVaultRecipient:                      thisIntent.L1FeeVaultRecipient,
		SequencerFeeVaultRecipient:               thisIntent.SequencerFeeVaultRecipient,
		OperatorFeeVaultRecipient:                thisIntent.OperatorFeeVaultRecipient,
		GovernanceTokenOwner:                     overrides.GovernanceTokenOwner,
		Fork:                                     big.NewInt(schedule.SolidityForkNumber(1)),
		DeployCrossL2Inbox:                       len(intent.Chains) > 1,
		EnableGovernance:                         overrides.EnableGovernance,
		FundDevAccounts:                          overrides.FundDevAccounts,
		UseRevenueShare:                          thisIntent.UseRevenueShare,
		ChainFeesRecipient:                       thisIntent.ChainFeesRecipient,
		L1FeesDepositor:                          standard.L1FeesDepositor,
		// Custom Gas Token (CGT) configuration from intent
		UseCustomGasToken:          cgt.UseCustomGasToken,
		GasPayingTokenName:         cgt.GasPayingTokenName,
		GasPayingTokenSymbol:       cgt.GasPayingTokenSymbol,
		NativeAssetLiquidityAmount: cgt.NativeAssetLiquidityAmount,
		LiquidityControllerOwner:   cgt.LiquidityControllerOwner,
	}, nil
}

func calculateL2GenesisOverrides(intent *state.Intent, thisIntent *state.ChainIntent) (l2GenesisOverrides, *genesis.UpgradeScheduleDeployConfig, error) {
	schedule := standard.DefaultHardforkSchedule()

	overrides := defaultOverrides()
	// Special case for FundDevAccounts since it's both an intent value and an override.
	overrides.FundDevAccounts = intent.FundDevAccounts

	var err error
	if len(intent.GlobalDeployOverrides) > 0 {
		schedule, err = jsonutil.MergeJSON(schedule, intent.GlobalDeployOverrides)
		if err != nil {
			return l2GenesisOverrides{}, nil, fmt.Errorf("failed to merge global deploy overrides: %w", err)
		}
		overrides, err = jsonutil.MergeJSON(overrides, intent.GlobalDeployOverrides)
		if err != nil {
			return l2GenesisOverrides{}, nil, fmt.Errorf("failed to merge global deploy overrides: %w", err)
		}
	}

	if len(thisIntent.DeployOverrides) > 0 {
		schedule, err = jsonutil.MergeJSON(schedule, thisIntent.DeployOverrides)
		if err != nil {
			return l2GenesisOverrides{}, nil, fmt.Errorf("failed to merge L2 deploy overrides: %w", err)
		}
		overrides, err = jsonutil.MergeJSON(overrides, thisIntent.DeployOverrides)
		if err != nil {
			return l2GenesisOverrides{}, nil, fmt.Errorf("failed to merge global deploy overrides: %w", err)
		}
	}

	return overrides, schedule, nil
}

// buildCGTConfig returns the CGT configuration when enabled, otherwise an empty config.
func buildCGTConfig(intent *state.ChainIntent) cgtConfig {
	if !intent.IsCustomGasTokenEnabled() {
		return cgtConfig{
			UseCustomGasToken:          false,
			GasPayingTokenName:         "",
			GasPayingTokenSymbol:       "",
			NativeAssetLiquidityAmount: big.NewInt(0),
			LiquidityControllerOwner:   common.Address{},
		}
	}
	return cgtConfig{
		UseCustomGasToken:          true,
		GasPayingTokenName:         intent.CustomGasToken.Name,
		GasPayingTokenSymbol:       intent.CustomGasToken.Symbol,
		NativeAssetLiquidityAmount: intent.GetInitialLiquidity(),
		LiquidityControllerOwner:   intent.GetLiquidityControllerOwner(),
	}
}

func shouldGenerateL2Genesis(thisChainState *state.ChainState) bool {
	return thisChainState.Allocs == nil
}

func wdNetworkToBig(wd genesis.WithdrawalNetwork) *big.Int {
	n := wd.ToUint8()
	return big.NewInt(int64(n))
}

func defaultOverrides() l2GenesisOverrides {
	return l2GenesisOverrides{
		FundDevAccounts:                          false,
		BaseFeeVaultMinimumWithdrawalAmount:      standard.VaultMinWithdrawalAmount,
		L1FeeVaultMinimumWithdrawalAmount:        standard.VaultMinWithdrawalAmount,
		SequencerFeeVaultMinimumWithdrawalAmount: standard.VaultMinWithdrawalAmount,
		OperatorFeeVaultMinimumWithdrawalAmount:  standard.VaultMinWithdrawalAmount,
		BaseFeeVaultWithdrawalNetwork:            "local",
		L1FeeVaultWithdrawalNetwork:              "local",
		SequencerFeeVaultWithdrawalNetwork:       "local",
		OperatorFeeVaultWithdrawalNetwork:        "local",
		EnableGovernance:                         false,
		GovernanceTokenOwner:                     standard.GovernanceTokenOwner,
	}
}
