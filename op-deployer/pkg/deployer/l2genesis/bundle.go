package l2genesis

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"reflect"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
)

//go:embed BundleGenesis.s.sol
var bundleScript []byte

// GenerateFromArtifacts uses only the L2 artifacts selected by the deployment
// intent. A release bundle may contain neither sources nor a Forge project.
func GenerateFromArtifacts(ctx context.Context, artifacts foundry.StatDirFs, deployer common.Address, input any) (*foundry.ForgeAllocs, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if artifacts == nil {
		return nil, fmt.Errorf("missing L2 contract artifacts")
	}
	af := foundry.ArtifactsFS{FS: artifacts}
	script, err := af.ReadArtifact("L2Genesis.s.sol", "L2Genesis")
	if err != nil {
		return nil, fmt.Errorf("load L2Genesis: %w", err)
	}
	data, err := encodeRun(script.ABI, input)
	if err != nil {
		return nil, fmt.Errorf("encode L2Genesis.run: %w", err)
	}
	dir, err := forge.PrepareBundle(ctx, artifacts, "BundleGenesis.s.sol", bundleScript)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	return runForge(ctx, dir, deployer, "scripts/BundleGenesis.s.sol:BundleGenesis", data)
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
	return contract.Pack("run", input)
}
