package deployer

import (
	"context"
	"fmt"

	"github.com/ethereum-optimism/optimism/op-service/ioutil"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/opcm"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/pipeline"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

func MantleApplyPipeline(
	ctx context.Context,
	opts ApplyPipelineOpts,
) error {
	if _, err := NewDeploymentTarget(string(opts.DeploymentTarget)); err != nil {
		return err
	}
	intent := opts.Intent
	if err := intent.Check(); err != nil {
		return err
	}
	st := opts.State

	deployer := common.Address{0x01}
	if opts.DeployerPrivateKey != nil {
		deployer = crypto.PubkeyToAddress(opts.DeployerPrivateKey.PublicKey)
	}

	if opts.DeploymentTarget == DeploymentTargetGenesis {
		if err := checkNoL1DeployerPrefund(intent, deployer); err != nil {
			return err
		}
	}

	l1ArtifactsFS, err := artifacts.Download(ctx, intent.L1ContractsLocator, ioutil.BarProgressor(), opts.CacheDir)
	if err != nil {
		return fmt.Errorf("failed to download L1 artifacts: %w", err)
	}

	var l2ArtifactsFS foundry.StatDirFs
	if intent.L1ContractsLocator.Equal(intent.L2ContractsLocator) {
		l2ArtifactsFS = l1ArtifactsFS
	} else {
		l2Afs, err := artifacts.Download(ctx, intent.L2ContractsLocator, ioutil.BarProgressor(), opts.CacheDir)
		if err != nil {
			return fmt.Errorf("failed to download L2 artifacts: %w", err)
		}
		l2ArtifactsFS = l2Afs
	}

	bundle := pipeline.ArtifactsBundle{
		L1: l1ArtifactsFS,
		L2: l2ArtifactsFS,
	}

	var l1Client *ethclient.Client
	var live *opcm.ForgeLive
	var genesis *forge.GenesisState
	var mantleScripts *opcm.MantleScripts

	switch opts.DeploymentTarget {
	case DeploymentTargetLive:
		live, err = opcm.NewForgeLive(ctx, bundle.L1, opts.L1RPCUrl, opts.DeployerPrivateKey, opts.Logger)
		if err != nil {
			return fmt.Errorf("prepare Forge deployment: %w", err)
		}
		defer live.Close()
		l1Client = live.Client
		mantleScripts, err = opcm.NewMantleLiveScripts(ctx, live)
		if err != nil {
			return fmt.Errorf("load Mantle scripts: %w", err)
		}
	case DeploymentTargetGenesis:
		genesis = forge.NewGenesisState(deployer, intent.L1ChainID, true)
		runner, err := forge.NewGenesisBundle(ctx, bundle.L1, genesis)
		if err != nil {
			return fmt.Errorf("prepare Mantle L1 genesis: %w", err)
		}
		defer runner.Close()
		mantleScripts, err = opcm.NewMantleGenesisScripts(ctx, runner, bundle.L1)
		if err != nil {
			return fmt.Errorf("load Mantle genesis scripts: %w", err)
		}
	default:
		return fmt.Errorf("invalid deployment target: '%s'", opts.DeploymentTarget)
	}

	pEnv := &pipeline.Env{
		StateWriter: opts.StateWriter,

		Live:          live,
		Genesis:       genesis,
		L1Client:      l1Client,
		Logger:        opts.Logger,
		Deployer:      deployer,
		MantleScripts: mantleScripts,
	}

	pline := []pipelineStage{
		{"init", func() error {
			if opts.DeploymentTarget == DeploymentTargetGenesis {
				return pipeline.InitGenesisStrategy(pEnv, intent, st)
			}
			return pipeline.InitLiveStrategy(ctx, pEnv, intent, st)
		}},
	}

	// Deploy all OP Chains first.
	for _, chain := range intent.Chains {
		chainID := chain.ID
		pline = append(pline, pipelineStage{
			fmt.Sprintf("deploy-proxies-%s", chainID.Hex()),
			func() error {
				return pipeline.DeployMantleProxies(pEnv, intent, st, chainID)
			},
		}, pipelineStage{
			fmt.Sprintf("deploy-implementations-%s", chainID.Hex()),
			func() error {
				return pipeline.DeployMantleImplementations(pEnv, intent, st, chainID)
			},
		}, pipelineStage{
			fmt.Sprintf("deploy-opchain-%s", chainID.Hex()),
			func() error {
				return pipeline.DeployMantleOPChain(pEnv, intent, st, chainID)
			},
		}, pipelineStage{
			fmt.Sprintf("generate-l2-genesis-%s", chainID.Hex()),
			func() error {
				return pipeline.GenerateMantleL2Genesis(ctx, pEnv, intent, bundle, st, chainID)
			},
		})
	}

	if opts.DeploymentTarget == DeploymentTargetGenesis {
		for _, chain := range intent.Chains {
			chainID := chain.ID
			pline = append(pline, pipelineStage{
				"prefund-l2-dev-genesis",
				func() error {
					return pipeline.PrefundL2DevGenesis(pEnv, intent, st, chainID)
				},
			})
		}

		pline = append(pline, pipelineStage{
			"prefund-l1-dev-genesis",
			func() error {
				return pipeline.PrefundL1DevGenesis(pEnv, intent, st)
			},
		})

		pline = append(pline, pipelineStage{
			"preinstall-l1-dev-genesis",
			func() error {
				return pipeline.PreinstallMantleL1DevGenesis(pEnv, intent, st)
			},
		})

		pline = append(pline, pipelineStage{
			"seal-l1-dev-genesis",
			func() error {
				return pipeline.SealL1DevGenesis(pEnv, intent, st)
			},
		})
	}

	// Set start block after all OP chains have been deployed, since the
	// genesis strategy requires all the OP chains to exist in genesis.
	for _, chain := range intent.Chains {
		chainID := chain.ID
		pline = append(pline, pipelineStage{
			fmt.Sprintf("set-start-block-%s", chainID.Hex()),
			func() error {
				if opts.DeploymentTarget == DeploymentTargetGenesis {
					return pipeline.SetStartBlockGenesisStrategy(pEnv, intent, st, chainID)
				}
				return pipeline.SetStartBlockLiveStrategy(ctx, intent, pEnv, st, chainID)
			},
		})
	}

	// Generate the interop dependency set
	pline = append(pline, pipelineStage{
		"generate-interop-depset",
		func() error {
			return pipeline.GenerateInteropDepset(ctx, pEnv, intent, st)
		},
	})

	// Generate the prestate for all chains
	pline = append(pline, pipelineStage{
		"deploy-pre-state",
		func() error {
			return pipeline.GeneratePreState(ctx, pEnv, intent, st, opts.PreStateBuilder)
		},
	})

	// Run through the pipeline.
	for _, stage := range pline {
		if err := stage.apply(); err != nil {
			return fmt.Errorf("error in pipeline stage apply: %w", err)
		}
		if err := pEnv.StateWriter.WriteState(st); err != nil {
			return fmt.Errorf("failed to write state: %w", err)
		}
	}

	st.AppliedIntent = intent
	if err := pEnv.StateWriter.WriteState(st); err != nil {
		return fmt.Errorf("failed to write state: %w", err)
	}

	return nil
}

// The deployer is removed from the genesis after the last script. Its CREATE
// nonce cannot be reset safely on a funded account (upstream OP #24173).
func checkNoL1DeployerPrefund(intent *state.Intent, deployer common.Address) error {
	if intent.L1DevGenesisParams == nil {
		return nil
	}
	if _, ok := intent.L1DevGenesisParams.Prefund[deployer]; ok {
		return fmt.Errorf("l1DevGenesisParams.prefund has an entry for the deployer %s, whose account a genesis apply removes from the L1 genesis; prefund another account instead", deployer)
	}
	return nil
}
