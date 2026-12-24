package pipeline

import (
	"context"
	"fmt"
	"math/big"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-chain-ops/genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/l2genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
	"github.com/ethereum-optimism/optimism/op-service/jsonutil"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
)

func GenerateMantleL2Genesis(ctx context.Context, pEnv *Env, intent *state.Intent, bundle ArtifactsBundle, st *state.State, chainID common.Hash) error {
	lgr := pEnv.Logger.New("stage", "generate-mantle-l2-genesis")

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

	lgr.Info("generating Mantle L2 genesis", "id", chainID.Hex())

	input, err := mantleL2GenesisInput(intent, thisIntent, thisChainState)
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

func mantleL2GenesisInput(intent *state.Intent, thisIntent *state.ChainIntent, thisChainState *state.ChainState) (l2genesis.Input, error) {
	overrides, schedule, err := calculateMantleL2GenesisOverrides(intent, thisIntent)
	if err != nil {
		return l2genesis.Input{}, fmt.Errorf("failed to calculate L2 genesis overrides: %w", err)
	}

	fork, err := l2genesis.MantleFork(schedule)
	if err != nil {
		return l2genesis.Input{}, err
	}

	return l2genesis.Input{
		L1ChainID:                   new(big.Int).SetUint64(intent.L1ChainID),
		L2ChainID:                   thisIntent.ID.Big(),
		L1CrossDomainMessengerProxy: thisChainState.L1CrossDomainMessengerProxy,
		L1StandardBridgeProxy:       thisChainState.L1StandardBridgeProxy,
		L1ERC721BridgeProxy:         thisChainState.L1Erc721BridgeProxy,
		L1MNTAddress:                thisIntent.L1MNT,
		OpChainProxyAdminOwner:      thisIntent.Roles.L2ProxyAdminOwner,
		BaseFeeVaultRecipient:       thisIntent.BaseFeeVaultRecipient,
		L1FeeVaultRecipient:         thisIntent.L1FeeVaultRecipient,
		SequencerFeeVaultRecipient:  thisIntent.SequencerFeeVaultRecipient,
		OperatorFeeVaultRecipient:   thisIntent.OperatorFeeVaultRecipient,
		GasPriceOracleOwner:         thisIntent.GasPriceOracleOwner,
		GasPriceOracleTokenRatio:    new(big.Int).SetUint64(thisIntent.GasPriceOracleTokenRatio),
		MantleFork:                  fork,
		FundDevAccounts:             overrides.FundDevAccounts,
	}, nil
}

func calculateMantleL2GenesisOverrides(intent *state.Intent, thisIntent *state.ChainIntent) (l2GenesisOverrides, *genesis.UpgradeScheduleDeployConfig, error) {
	schedule := genesis.DefaultMantleHardforkSchedule()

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

// DefaultMantleL2GenesisStates generates a standalone genesis from the local contracts project.
func DefaultMantleL2GenesisStates(logger log.Logger, deployer common.Address, config *genesis.DeployConfig) (*foundry.ForgeAllocs, error) {
	logger.Info("generating L2 genesis with Forge", "id", config.L2ChainID)
	input, err := l2genesis.FromConfig(config)
	if err != nil {
		return nil, err
	}
	return l2genesis.GenerateWithLogger(context.Background(), logger, "", deployer, input)
}
