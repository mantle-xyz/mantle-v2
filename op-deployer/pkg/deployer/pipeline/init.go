package pipeline

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/ethereum-optimism/optimism/op-chain-ops/addresses"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/broadcaster"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/opcm"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
)

func IsSupportedStateVersion(version int) bool {
	return version == 1
}

func InitLiveStrategy(ctx context.Context, env *Env, intent *state.Intent, st *state.State) error {
	lgr := env.Logger.New("stage", "init", "strategy", "live")
	lgr.Info("initializing pipeline")

	if err := initCommonChecks(intent, st); err != nil {
		return err
	}

	l1ChainID, err := env.L1Client.ChainID(ctx)
	if err != nil {
		return fmt.Errorf("failed to get L1 chain ID: %w", err)
	}

	if l1ChainID.Cmp(intent.L1ChainIDBig()) != 0 {
		return fmt.Errorf("l1 chain ID mismatch: got %d, expected %d", l1ChainID, intent.L1ChainID)
	}

	if env.Live != nil && env.Live.ChainID() != intent.L1ChainID {
		return fmt.Errorf("live signer chain ID mismatch: got %d, expected %d", env.Live.ChainID(), intent.L1ChainID)
	}

	hasPredeployedOPCM := intent.OPCMAddress != nil

	if hasPredeployedOPCM {
		if intent.SuperchainConfigProxy != nil {
			return fmt.Errorf("cannot set superchain config proxy for predeployed OPCM")
		}

		if intent.SuperchainRoles != nil {
			return fmt.Errorf("cannot set superchain roles for predeployed OPCM")
		}

		superDeployment, superRoles, err := PopulateSuperchainState(ctx, env.L1Client, *intent.OPCMAddress, nil)
		if err != nil {
			return fmt.Errorf("error populating superchain state: %w", err)
		}
		st.SuperchainDeployment = superDeployment
		st.SuperchainRoles = superRoles
		if st.ImplementationsDeployment == nil {
			st.ImplementationsDeployment = &addresses.ImplementationsContracts{
				OpcmImpl: *intent.OPCMAddress,
			}
		}
	}

	deployerCode, err := env.L1Client.CodeAt(ctx, broadcaster.DeterministicDeployerAddress, nil)
	if err != nil {
		return fmt.Errorf("failed to get deployer code: %w", err)
	}
	if len(deployerCode) == 0 {
		return fmt.Errorf("deterministic deployer is not deployed on this chain - please deploy it first")
	}

	// If the state has never been applied, we don't need to perform
	// any additional checks.
	if st.AppliedIntent == nil {
		return nil
	}

	// If the state has been applied, we need to check if any immutable
	// fields have changed.
	if st.AppliedIntent.L1ChainID != intent.L1ChainID {
		return immutableErr("L1ChainID", st.AppliedIntent.L1ChainID, intent.L1ChainID)
	}

	if st.AppliedIntent.FundDevAccounts != intent.FundDevAccounts {
		return immutableErr("fundDevAccounts", st.AppliedIntent.FundDevAccounts, intent.FundDevAccounts)
	}

	// TODO: validate individual

	return nil
}

func initCommonChecks(intent *state.Intent, st *state.State) error {
	// Ensure the state version is supported.
	if !IsSupportedStateVersion(st.Version) {
		return fmt.Errorf("unsupported state version: %d", st.Version)
	}

	if st.Create2Salt == (common.Hash{}) {
		_, err := rand.Read(st.Create2Salt[:])
		if err != nil {
			return fmt.Errorf("failed to generate CREATE2 salt: %w", err)
		}
	}

	return nil
}

func InitGenesisStrategy(env *Env, intent *state.Intent, st *state.State) error {
	lgr := env.Logger.New("stage", "init", "strategy", "genesis")
	lgr.Info("initializing pipeline")

	if err := initCommonChecks(intent, st); err != nil {
		return err
	}

	if intent.SuperchainRoles == nil {
		return fmt.Errorf("superchain roles must be set for genesis strategy")
	}

	// Mostly a stub for now.

	return nil
}

func immutableErr(field string, was, is any) error {
	return fmt.Errorf("%s is immutable: was %v, is %v", field, was, is)
}

// PopulateSuperchainState reads the OPCM deployment at one L1 block. The
// OP proxies answer admin and implementation calls from the zero address.
// Mantle's supported releases still expose ProtocolVersions on the OPCM.
func PopulateSuperchainState(ctx context.Context, client *ethclient.Client, manager common.Address, number *big.Int) (*addresses.SuperchainContracts, *addresses.SuperchainRoles, error) {
	head, err := client.HeaderByNumber(ctx, number)
	if err != nil {
		return nil, nil, fmt.Errorf("read L1 header: %w", err)
	}
	hash := head.Hash()
	get := func(addr common.Address, name string) (common.Address, error) {
		value, err := opcm.NewContractAtHash(addr, client, hash).GenericAddressGetter(ctx, name)
		if err != nil {
			return common.Address{}, fmt.Errorf("read %s.%s at %s: %w", addr, name, hash, err)
		}
		return value, nil
	}
	var dep addresses.SuperchainContracts
	var roles addresses.SuperchainRoles
	dep.SuperchainConfigProxy, err = get(manager, "superchainConfig")
	if err != nil {
		return nil, nil, err
	}
	dep.ProtocolVersionsProxy, err = get(manager, "protocolVersions")
	if err != nil {
		return nil, nil, err
	}
	dep.SuperchainProxyAdminImpl, err = get(dep.SuperchainConfigProxy, "admin")
	if err != nil {
		return nil, nil, err
	}
	dep.SuperchainConfigImpl, err = get(dep.SuperchainConfigProxy, "implementation")
	if err != nil {
		return nil, nil, err
	}
	dep.ProtocolVersionsImpl, err = get(dep.ProtocolVersionsProxy, "implementation")
	if err != nil {
		return nil, nil, err
	}
	roles.SuperchainGuardian, err = get(dep.SuperchainConfigProxy, "guardian")
	if err != nil {
		return nil, nil, err
	}
	roles.SuperchainProxyAdminOwner, err = get(dep.SuperchainProxyAdminImpl, "owner")
	if err != nil {
		return nil, nil, err
	}
	roles.ProtocolVersionsOwner, err = get(dep.ProtocolVersionsProxy, "owner")
	if err != nil {
		return nil, nil, err
	}
	return &dep, &roles, nil
}
