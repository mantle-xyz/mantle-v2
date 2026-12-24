// Package l2genesis runs the Mantle L2 genesis script without an in-process EVM.
package l2genesis

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-chain-ops/genesis"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts/bundle"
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

// MantleFork checks the final schedule before selecting the L2Genesis script enum.
func MantleFork(schedule *genesis.UpgradeScheduleDeployConfig) (*big.Int, error) {
	if err := schedule.MantleCheck(log.Root()); err != nil {
		return nil, fmt.Errorf("invalid Mantle fork schedule: %w", err)
	}
	// ProxyOwnerUpgrade is the earliest fork supported by the script. After
	// checking the order, no later fork can be active at genesis without it.
	if offset := schedule.L2GenesisMantleProxyOwnerUpgradeTimeOffset; offset == nil || *offset != 0 {
		return nil, fmt.Errorf("ProxyOwnerUpgrade must be active at genesis")
	}
	return big.NewInt(schedule.SolidityMantleForkNumber(1)), nil
}

func FromConfig(config *genesis.DeployConfig) (Input, error) {
	fork, err := MantleFork(&config.UpgradeScheduleDeployConfig)
	if err != nil {
		return Input{}, err
	}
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
		MantleFork:                  fork,
		FundDevAccounts:             config.FundDevAccounts,
	}, nil
}

// Generate uses the selected contracts build and the same script as op-deployer.
func Generate(ctx context.Context, contractsDir string, deployer common.Address, input Input) (*foundry.ForgeAllocs, error) {
	return GenerateWithLogger(ctx, log.Root(), contractsDir, deployer, input)
}

// GenerateWithLogger reports the selected project to the command's logger.
// Without an explicit directory, prefer the frozen project from the checkout.
// An independent L1 deployment can rewrite the working tree's Forge cache.
func GenerateWithLogger(ctx context.Context, logger log.Logger, contractsDir string, deployer common.Address, input Input) (*foundry.ForgeAllocs, error) {
	if contractsDir == "" {
		_, file, _, ok := runtime.Caller(0)
		if !ok || !filepath.IsAbs(file) {
			return nil, fmt.Errorf("cannot locate contracts checkout, specify --foundry-dir")
		}
		root, err := opservice.FindMonorepoRoot(filepath.Dir(file))
		if err != nil {
			return nil, fmt.Errorf("cannot locate contracts checkout, specify --foundry-dir: %w", err)
		}
		return generateFromCheckout(ctx, logger, root, deployer, input)
	}
	return generateFromDir(ctx, logger, contractsDir, deployer, input)
}

func generateFromCheckout(ctx context.Context, logger log.Logger, root string, deployer common.Address, input Input) (*foundry.ForgeAllocs, error) {
	path := filepath.Join(root, "op-deployer", "pkg", "deployer", "artifacts", "forge-artifacts", "artifacts.tzst")
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return generateFromDir(ctx, logger, filepath.Join(root, "packages", "contracts-bedrock"), deployer, input)
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	tmp, err := os.MkdirTemp("", "op-node-genesis-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	digest := sha256.New()
	stream := io.TeeReader(file, digest)
	fs, err := bundle.Extract(tmp, stream)
	if err != nil {
		return nil, fmt.Errorf("load %s (run just op-deployer/copy-contract-artifacts): %w", path, err)
	}
	// Include any bytes the archive reader buffered or left after the last tar entry.
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return nil, fmt.Errorf("hash %s: %w", path, err)
	}
	logger.Info("Using L2 genesis bundle", "path", path, "commit", projectCommit(filepath.Dir(fmt.Sprint(fs))), "sha256", fmt.Sprintf("%x", digest.Sum(nil)))
	allocs, err := GenerateFromArtifacts(ctx, fs, deployer, input.L2ChainID, input)
	if err != nil {
		return nil, fmt.Errorf("generate from %s (rebuild the contracts and bundle together): %w", path, err)
	}
	return allocs, nil
}

func generateFromDir(ctx context.Context, logger log.Logger, contractsDir string, deployer common.Address, input Input) (*foundry.ForgeAllocs, error) {
	dir := filepath.Join(contractsDir, "forge-artifacts")
	path := filepath.Join(dir, "L2Genesis.s.sol", "L2Genesis.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("missing L2Genesis artifact (run just build-no-tests in %s or specify --foundry-dir): %w", contractsDir, err)
	}
	logger.Info("Using L2 genesis project", "artifact", path, "commit", projectCommit(contractsDir), "artifact_sha256", fmt.Sprintf("%x", sha256.Sum256(data)))
	return GenerateFromArtifacts(ctx, foundry.OpenArtifactsDir(dir).FS, deployer, input.L2ChainID, input)
}

func projectCommit(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "COMMIT"))
	if err != nil || len(strings.TrimSpace(string(data))) == 0 {
		return "unknown"
	}
	return strings.TrimSpace(string(data))
}
