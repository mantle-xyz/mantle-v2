// Package l2genesis runs the Mantle L2 genesis script without an in-process EVM.
package l2genesis

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ethereum/go-ethereum/common"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-chain-ops/genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	opservice "github.com/ethereum-optimism/optimism/op-service"
)

// Input matches the field order of L2Genesis.Input in scripts/L2Genesis.s.sol.
type Input struct {
	L1ChainID                   *big.Int
	L2ChainID                   *big.Int
	L1CrossDomainMessengerProxy common.Address
	L1StandardBridgeProxy       common.Address
	L1ERC721BridgeProxy         common.Address
	L1MNTAddress                common.Address
	OpChainProxyAdminOwner      common.Address
	SequencerFeeVaultRecipient  common.Address
	BaseFeeVaultRecipient       common.Address
	L1FeeVaultRecipient         common.Address
	OperatorFeeVaultRecipient   common.Address
	GasPriceOracleOwner         common.Address
	GasPriceOracleTokenRatio    *big.Int
	MantleFork                  *big.Int
	FundDevAccounts             bool
}

func FromConfig(config *genesis.DeployConfig) Input {
	return Input{
		L1ChainID:                   new(big.Int).SetUint64(config.L1ChainID),
		L2ChainID:                   new(big.Int).SetUint64(config.L2ChainID),
		L1CrossDomainMessengerProxy: config.L1CrossDomainMessengerProxy,
		L1StandardBridgeProxy:       config.L1StandardBridgeProxy,
		L1ERC721BridgeProxy:         config.L1ERC721BridgeProxy,
		L1MNTAddress:                config.L1MantleToken,
		OpChainProxyAdminOwner:      config.ProxyAdminOwner,
		BaseFeeVaultRecipient:       config.BaseFeeVaultRecipient,
		L1FeeVaultRecipient:         config.L1FeeVaultRecipient,
		SequencerFeeVaultRecipient:  config.SequencerFeeVaultRecipient,
		OperatorFeeVaultRecipient:   config.OperatorFeeVaultRecipient,
		GasPriceOracleOwner:         config.GasPriceOracleOwner,
		GasPriceOracleTokenRatio:    new(big.Int).SetUint64(config.GasPriceOracleTokenRatio),
		MantleFork:                  big.NewInt(config.SolidityMantleForkNumber(1)),
		FundDevAccounts:             config.FundDevAccounts,
	}
}

// Generate runs the local contracts project offline. It never broadcasts or needs
// a signing key. An empty contractsDir selects the source checkout, at build time.
func Generate(ctx context.Context, contractsDir string, deployer common.Address, input Input) (*foundry.ForgeAllocs, error) {
	if contractsDir == "" {
		_, file, _, ok := runtime.Caller(0)
		if !ok || !filepath.IsAbs(file) {
			return nil, fmt.Errorf("cannot locate contracts checkout, specify --foundry-dir")
		}
		root, err := opservice.FindMonorepoRoot(filepath.Dir(file))
		if err != nil {
			return nil, fmt.Errorf("cannot locate contracts checkout, specify --foundry-dir: %w", err)
		}
		contractsDir = filepath.Join(root, "packages", "contracts-bedrock")
	}
	dir, err := filepath.Abs(contractsDir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, "foundry.toml")); err != nil {
		return nil, fmt.Errorf("locate contracts-bedrock project: %w", err)
	}
	encoder := forge.BytesScriptEncoder[Input]{TypeName: "Input"}
	data, err := encoder.Encode(input)
	if err != nil {
		return nil, fmt.Errorf("encode L2 genesis input: %w", err)
	}
	return runForge(ctx, dir, deployer, "scripts/L2GenesisForge.s.sol:L2GenesisForge", data)
}

func runForge(ctx context.Context, dir string, deployer common.Address, script string, data []byte) (*foundry.ForgeAllocs, error) {
	// Keep each dump private and inside the write permissions of foundry.toml.
	scratch := filepath.Join(dir, ".testdata")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		return nil, fmt.Errorf("prepare genesis output directory: %w", err)
	}
	tmp, err := os.MkdirTemp(scratch, "l2-genesis-")
	if err != nil {
		return nil, fmt.Errorf("create temporary genesis directory: %w", err)
	}
	defer os.RemoveAll(tmp)
	output := filepath.Join(tmp, "allocs.json")

	client := forge.NewClient(forge.PathBinary())
	client.Wd = dir
	client.Env = append(forge.ScriptEnv(), "MANTLE_L2_ALLOCS="+output)
	var stdout, stderr bytes.Buffer
	client.Stdout, client.Stderr = &stdout, &stderr
	if _, err := client.RunScript(ctx, script, "runWithBytes(bytes)", data, "--offline", "--quiet", "--sender", deployer.Hex()); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("generate L2 allocation with Forge: %w\n%s%s", err, stdout.String(), stderr.String())
	}

	allocs, err := foundry.LoadForgeAllocs(output)
	if err != nil {
		return nil, err
	}
	// Exclude the script sender and reads of unset storage slots from genesis.
	delete(allocs.Accounts, deployer)
	for _, account := range allocs.Accounts {
		for slot, value := range account.Storage {
			if value == (common.Hash{}) {
				delete(account.Storage, slot)
			}
		}
	}
	return allocs, nil
}
