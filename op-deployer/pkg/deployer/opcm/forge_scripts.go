package opcm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
)

// GameScripts selects the VM contracts required by all chains in the intent.
type GameScripts struct{ Alphabet, MIPS bool }

type scriptLoader func(name string, readOnly bool) (forge.ForgeScript, error)

func (l *ForgeLive) scriptLoader(ctx context.Context) scriptLoader {
	return func(name string, readOnly bool) (forge.ForgeScript, error) {
		return l.LiveScript(ctx, name, readOnly)
	}
}

func genesisScriptLoader(ctx context.Context, bundle *forge.GenesisBundle, artifacts foundry.StatDirFs) scriptLoader {
	f := foundry.ArtifactsFS{FS: artifacts}
	return func(name string, _ bool) (forge.ForgeScript, error) {
		return loadBundleScript(f, name, func(_ abi.ABI, data []byte) ([]byte, error) {
			return bundle.Run(ctx, name, data)
		})
	}
}

func (load scriptLoader) preinstalls(method string) (func() error, error) {
	pre, err := load("SetPreinstalls", false)
	if err != nil {
		return nil, err
	}
	data, err := pre.ABI().Pack(method)
	if err != nil {
		return nil, err
	}
	return func() error { _, err := pre.Call(data); return err }, nil
}

func NewGenesisScripts(ctx context.Context, bundle *forge.GenesisBundle, artifacts foundry.StatDirFs, games GameScripts) (*Scripts, error) {
	load := genesisScriptLoader(ctx, bundle, artifacts)
	scripts, err := newForgeScripts(load, artifacts, games)
	if err != nil {
		return nil, err
	}
	scripts.SetPreinstalls, err = load.preinstalls("setPreinstalls")
	if err != nil {
		return nil, fmt.Errorf("bind SetPreinstalls: %w", err)
	}
	return scripts, nil
}

func NewLiveScripts(ctx context.Context, live *ForgeLive, games GameScripts) (*Scripts, error) {
	return newForgeScripts(live.scriptLoader(ctx), live.artifacts.FS, games)
}

func loadDeployment[I, O any](load scriptLoader, name string, readOnly bool) (forge.DeployScriptWithOutput[I, O], error) {
	s, err := load(name, readOnly)
	if err != nil {
		return nil, err
	}
	return forge.NewDeployScriptWithOutput[I, O](s, "run")
}

// Bind all required release ABIs before the first live send.
func newForgeScripts(load scriptLoader, artifacts fs.FS, games GameScripts) (*Scripts, error) {
	var out Scripts
	var err error
	out.DeploySuperchain, err = loadDeployment[DeploySuperchainInput, DeploySuperchainOutput](load, "DeploySuperchain", false)
	if err != nil {
		return nil, err
	}
	out.DeployImplementations, err = loadDeployment[DeployImplementationsInput, DeployImplementationsOutput](load, "DeployImplementations", false)
	if err != nil {
		return nil, err
	}
	out.DeployOPChain, err = loadDeployment[DeployOPChainInput, DeployOPChainOutput](load, "DeployOPChain", false)
	if err != nil {
		return nil, err
	}
	out.DeployAltDA, err = loadDeployment[DeployAltDAInput, DeployAltDAOutput](load, "DeployAltDA", false)
	if err != nil {
		return nil, err
	}
	out.ReadImplementationAddresses, err = loadDeployment[ReadImplementationAddressesInput, ReadImplementationAddressesOutput](load, "ReadImplementationAddresses", true)
	if err != nil {
		return nil, err
	}

	if !games.Alphabet && !games.MIPS {
		return &out, nil
	}
	if games.Alphabet {
		out.DeployAlphabetVM, err = loadDeployment[DeployAlphabetVMInput, DeployAlphabetVMOutput](load, "DeployAlphabetVM", false)
		if err != nil {
			return nil, err
		}
	}
	if games.MIPS {
		// Older releases ship the typed entry point as DeployMIPS2 alongside
		// the legacy DeployMIPS(address,address) input/output contracts.
		name := "DeployMIPS"
		if _, err := fs.Stat(artifacts, "DeployMIPS2.s.sol/DeployMIPS2.json"); err == nil {
			name = "DeployMIPS2"
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		out.DeployMIPS, err = loadDeployment[DeployMIPS2Input, DeployMIPS2Output](load, name, false)
		if err != nil {
			return nil, err
		}
	}
	out.DeployDisputeGame, err = loadDeployment[DeployDisputeGameInput, DeployDisputeGameOutput](load, "DeployDisputeGame", false)
	if err != nil {
		return nil, err
	}
	factory, err := load("SetDisputeGameImpl", false)
	if err != nil {
		return nil, err
	}
	out.SetDisputeGameImpl, err = bindGameRegistration(factory)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Both OP registration ABIs select the factory overload by gameArgs length.
// UseV2 is used when constructing the arguments and is not a Solidity field.
type gameRegistration struct {
	Factory             common.Address
	Impl                common.Address
	AnchorStateRegistry common.Address
	GameType            uint32
	GameArgs            []byte
}

// Transitional releases overload run. Select the tuple by signature, not
// by the order in the artifact. Legacy bundles expose only run(address).
func bindGameRegistration(s forge.ForgeScript) (func(SetDisputeGameImplInput) error, error) {
	var typed, legacy *abi.Method
	for _, m := range s.ABI().Methods {
		if len(m.Outputs) != 0 {
			continue
		}
		switch m.Sig {
		case "run((address,address,address,uint32,bytes))":
			if !slices.Equal(m.Inputs[0].Type.TupleRawNames, []string{"factory", "impl", "anchorStateRegistry", "gameType", "gameArgs"}) {
				return nil, fmt.Errorf("unexpected SetDisputeGameImpl input fields")
			}
			typed = &m
		case "run(address)":
			legacy = &m
		}
	}
	method := typed
	if method == nil {
		method = legacy
	}
	if method == nil {
		return nil, fmt.Errorf("unsupported SetDisputeGameImpl.run ABI")
	}
	args := method.Inputs
	if typed == nil {
		// LegacyGameInput.sol expands this tuple into the input contract's
		// getters before invoking the release's original run(address) method.
		tuple, err := forge.GoStructToABITuple(reflect.TypeFor[gameRegistration](), "Input")
		if err != nil {
			return nil, err
		}
		args = abi.Arguments{{Type: tuple}}
	}
	return func(in SetDisputeGameImplInput) error {
		input := gameRegistration{in.Factory, in.Impl, in.AnchorStateRegistry, in.GameType, in.GameArgs}
		encoded, err := args.Pack(input)
		if err != nil {
			return err
		}
		_, err = s.Call(append(method.ID, encoded...))
		return err
	}, nil
}
