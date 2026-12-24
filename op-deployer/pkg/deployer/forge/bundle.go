package forge

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"github.com/ethereum/go-ethereum/accounts/abi"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
)

// NewProjectClient resolves the forge-artifacts directory returned by the release
// loader to its built project. Running a standalone set of JSON artifacts would
// mix releases, so reject it before starting a deployment.
func NewProjectClient(ctx context.Context, artifacts foundry.StatDirFs) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reflect.TypeOf(artifacts) != reflect.TypeOf(os.DirFS(".")) {
		return nil, fmt.Errorf("expected a local forge-artifacts directory")
	}
	dir := filepath.Clean(fmt.Sprint(artifacts))
	root := filepath.Dir(dir)
	if filepath.Base(dir) != "forge-artifacts" {
		return nil, fmt.Errorf("expected forge-artifacts under a built Forge project, got %s", dir)
	}
	for _, rel := range []string{"foundry.toml", compileCacheFile} {
		p := filepath.Join(root, rel)
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("use a complete deployment bundle or run just build-no-tests in packages/contracts-bedrock: %w", err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("expected a regular file at %s", p)
		}
	}
	binary, err := NewStandardBinary()
	if err != nil {
		return nil, err
	}
	if err = binary.Ensure(ctx); err != nil {
		return nil, fmt.Errorf("prepare forge: %w", err)
	}
	c := NewClient(binary)
	c.Wd = root
	c.FsPermissions = []FsPermission{ArtifactsReadPermission}
	// Errors are captured by RunScript. Do not stream raw RPC diagnostics.
	c.Stderr = io.Discard
	return c, nil
}

const entrypoint = "runWithBytes(bytes)"

// CheckEntrypoint also handles DeployImplementations' overload with a deployer address.
func CheckEntrypoint(name string, contract abi.ABI) error {
	for _, m := range contract.Methods {
		if m.Sig == entrypoint && len(m.Outputs) == 1 && m.Outputs[0].Type.T == abi.BytesTy {
			return nil
		}
	}
	return fmt.Errorf("%s requires %s returning bytes: rebuild the contracts bundle", name, entrypoint)
}

func (c *Client) RunDeployment(ctx context.Context, name string, input []byte, opts ...string) ([]byte, []Transaction, error) {
	result, err := c.RunScript(ctx, name, entrypoint, input, opts...)
	if err != nil {
		return nil, nil, err
	}
	output, err := unpackBytes(result.Returned)
	if err != nil {
		return nil, nil, fmt.Errorf("decode %s result: %w", name, err)
	}
	return output, result.Transactions, nil
}
