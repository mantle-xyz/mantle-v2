package opcm

import (
	"context"
	"fmt"
	"reflect"

	"github.com/ethereum/go-ethereum/accounts/abi"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
)

// A bundleScript binds the release ABI to either a genesis run or a live fork.
type bundleScript struct {
	name     string
	contract abi.ABI
	call     func(abi.ABI, []byte) ([]byte, error)
}

func (s *bundleScript) ABI() abi.ABI                     { return s.contract }
func (s *bundleScript) Name() string                     { return s.name }
func (s *bundleScript) Call(data []byte) ([]byte, error) { return s.call(s.contract, data) }

func loadBundleScript(fs foundry.ArtifactsFS, name string, call func(abi.ABI, []byte) ([]byte, error)) (*bundleScript, error) {
	a, err := fs.ReadArtifact(name+".s.sol", name)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", name, err)
	}
	if err := forge.CheckEntrypoint(name, a.ABI); err != nil {
		return nil, err
	}
	return &bundleScript{name: name, contract: a.ABI, call: call}, nil
}

func NewMantleGenesisScripts(ctx context.Context, bundle *forge.GenesisBundle, artifacts foundry.StatDirFs) (*MantleScripts, error) {
	load := genesisScriptLoader(ctx, bundle, artifacts)
	scripts, err := newMantleBundleScripts(load)
	if err != nil {
		return nil, err
	}
	scripts.SetPreinstalls, err = load.preinstalls("setMantlePreinstalls")
	if err != nil {
		return nil, err
	}

	return scripts, nil
}

func NewMantleLiveScripts(ctx context.Context, live *ForgeLive) (*MantleScripts, error) {
	// Each Mantle stage has a fixed broadcast sequence. Keep the checks local:
	// generic OP scripts may legitimately find an existing deployment and emit nothing.
	return newMantleBundleScripts(func(name string, readOnly bool) (forge.ForgeScript, error) {
		var required int
		switch name {
		case "DeployProxies":
			required = 14 // Nine creations, four configuration calls and AddressManager ownership.
		case "DeployImplementations":
			required = 7 // One creation per implementation.
		case "DeployOPChain":
			required = 8 // Seven proxy upgrades and ProxyAdmin ownership.
		default:
			return nil, fmt.Errorf("unknown Mantle deployment script %s", name)
		}
		return live.liveScript(ctx, name, readOnly, required)
	})
}

func newMantleBundleScripts(load scriptLoader) (*MantleScripts, error) {
	proxies, err := load("DeployProxies", false)
	if err != nil {
		return nil, err
	}
	m, ok := proxies.ABI().Methods["run"]
	if !ok || len(m.Inputs) != 0 || len(m.Outputs) != 1 || m.Outputs[0].Type.T != abi.TupleTy || !m.Outputs[0].Type.GetType().ConvertibleTo(reflect.TypeFor[MantleDeployProxiesOutput]()) {
		return nil, fmt.Errorf("incompatible DeployProxies.run ABI")
	}
	implementations, err := loadDeployment[MantleDeployImplementationsInput, MantleDeployImplementationsOutput](load, "DeployImplementations", false)
	if err != nil {
		return nil, err
	}
	chain, err := load("DeployOPChain", false)
	if err != nil {
		return nil, err
	}
	opChain, err := forge.NewDeployScriptWithoutOutput[MantleDeployOPChainInput](chain, "run")
	if err != nil {
		return nil, err
	}
	return &MantleScripts{
		DeployProxies:         proxies,
		DeployImplementations: implementations,
		DeployOPChain:         opChain,
	}, nil
}
