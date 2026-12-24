package l2genesis

import (
	"context"
	"fmt"
	"math/big"
	"reflect"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
)

// GenerateFromArtifacts uses the prebuilt L2 project selected by the deployment intent.
func GenerateFromArtifacts(ctx context.Context, artifacts foundry.StatDirFs, deployer common.Address, chainID *big.Int, input any) (*foundry.ForgeAllocs, error) {
	runner, data, err := prepare(ctx, artifacts, deployer, chainID, input)
	if err != nil {
		return nil, err
	}
	if _, err = runner.Run(ctx, "L2Genesis", data); err != nil {
		return nil, err
	}
	runner.State.Wipe(deployer)
	return runner.State.Allocs, nil
}

// Preflight checks exactly the same project, ABI and arguments as generation,
// without executing any script or requiring the future L1 proxy addresses.
func Preflight(ctx context.Context, artifacts foundry.StatDirFs, chainID *big.Int, input any) error {
	runner, _, err := prepare(ctx, artifacts, common.Address{}, chainID, input)
	if err != nil {
		return err
	}
	return runner.CheckCache(ctx, "L2Genesis")
}

func prepare(ctx context.Context, artifacts foundry.StatDirFs, deployer common.Address, chainID *big.Int, input any) (*forge.GenesisBundle, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if artifacts == nil {
		return nil, nil, fmt.Errorf("missing L2 contract artifacts")
	}
	af := foundry.ArtifactsFS{FS: artifacts}
	script, err := af.ReadArtifact("L2Genesis.s.sol", "L2Genesis")
	if err != nil {
		return nil, nil, fmt.Errorf("load L2Genesis: %w", err)
	}
	data, err := encodeRun(script.ABI, input)
	if err != nil {
		return nil, nil, fmt.Errorf("encode L2Genesis.run: %w", err)
	}
	if err := forge.CheckEntrypoint("L2Genesis", script.ABI); err != nil {
		return nil, nil, err
	}
	if chainID == nil || !chainID.IsUint64() || chainID.Sign() == 0 {
		return nil, nil, fmt.Errorf("invalid L2 chain ID %v", chainID)
	}
	state := forge.NewGenesisState(deployer, chainID.Uint64(), false)
	runner, err := forge.NewGenesisBundle(ctx, artifacts, state)
	if err != nil {
		return nil, nil, err
	}
	return runner, data, nil
}

// Matching the selector alone cannot detect swapped address fields. Require
// the exact tuple layout before passing the input to the bundle's ABI.
func encodeRun(contract abi.ABI, input any) ([]byte, error) {
	method, ok := contract.Methods["run"]
	if !ok || len(method.Inputs) != 1 || method.Inputs[0].Type.T != abi.TupleTy {
		return nil, fmt.Errorf("expected run with a single tuple input")
	}
	tuple := method.Inputs[0].Type
	typ := reflect.TypeOf(input)
	if typ == nil || typ.Kind() != reflect.Struct || typ.NumField() != tuple.TupleType.NumField() {
		return nil, fmt.Errorf("incompatible L2Genesis input %T for %s", input, method.Sig)
	}
	for i := 0; i < typ.NumField(); i++ {
		field, expected := typ.Field(i), tuple.TupleType.Field(i)
		// Signed and unsigned integers can share the same Go representation.
		abiType, err := forge.GoTypeToABIType(field.Type)
		if err != nil || abiType != tuple.TupleElems[i].String() {
			return nil, fmt.Errorf("incompatible L2Genesis field %s: Go type %s does not match %s", field.Name, field.Type, tuple.TupleElems[i])
		}
		if field.Name != expected.Name {
			return nil, fmt.Errorf("incompatible L2Genesis field %d: got %s %s, expected %s %s", i, field.Name, field.Type, expected.Name, expected.Type)
		}
		if field.Type.Kind() == reflect.Pointer && reflect.ValueOf(input).Field(i).IsNil() {
			return nil, fmt.Errorf("missing L2Genesis field %s", field.Name)
		}
	}
	return method.Inputs.Pack(input)
}
