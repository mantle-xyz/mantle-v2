package deployer

import (
	"context"
	"crypto/ecdsa"
	"fmt"
	"strings"

	"github.com/ethereum-optimism/optimism/op-service/ioutil"

	"github.com/ethereum-optimism/optimism/devnet-sdk/proofs/prestate"
	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/opcm"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/pipeline"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/verify"
	"github.com/ethereum-optimism/optimism/op-service/ctxinterrupt"
	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/urfave/cli/v2"
)

type ApplyConfig struct {
	L1RPCUrl         string
	Workdir          string
	PrivateKey       string
	DeploymentTarget DeploymentTarget
	Logger           log.Logger
	CacheDir         string
	privateKeyECDSA  *ecdsa.PrivateKey
	PreStateBuilder  pipeline.PreStateBuilder
}

func (a *ApplyConfig) Check() error {
	if _, err := NewDeploymentTarget(string(a.DeploymentTarget)); err != nil {
		return err
	}
	if a.Workdir == "" {
		return fmt.Errorf("workdir must be specified")
	}

	if a.PrivateKey != "" {
		privECDSA, err := crypto.HexToECDSA(strings.TrimPrefix(a.PrivateKey, "0x"))
		if err != nil {
			return fmt.Errorf("failed to parse private key: %w", err)
		}
		a.privateKeyECDSA = privECDSA
	}

	if a.Logger == nil {
		return fmt.Errorf("logger must be specified")
	}

	if a.DeploymentTarget == DeploymentTargetGenesis {
		if a.L1RPCUrl != "" {
			return fmt.Errorf("l1-rpc-url should not be specified when deployment-target is genesis")
		}
	}

	if a.DeploymentTarget == DeploymentTargetLive {
		if a.L1RPCUrl == "" {
			return fmt.Errorf("l1 RPC URL must be specified for live deployment")
		}

		if a.privateKeyECDSA == nil {
			return fmt.Errorf("private key must be specified for live deployment")
		}
	}

	return nil
}

func ApplyCLI() func(cliCtx *cli.Context) error {
	return func(cliCtx *cli.Context) error {
		logCfg := oplog.ReadCLIConfig(cliCtx)
		l := oplog.NewLogger(oplog.AppOut(cliCtx), logCfg)
		oplog.SetGlobalLogHandler(l.Handler())

		l1RPCUrl := cliCtx.String(L1RPCURLFlagName)
		workdir := cliCtx.String(WorkdirFlagName)
		privateKey := cliCtx.String(PrivateKeyFlagName)
		cacheDir := cliCtx.String(CacheDirFlagName)
		depTarget, err := NewDeploymentTarget(cliCtx.String(DeploymentTargetFlag.Name))
		if err != nil {
			return fmt.Errorf("failed to parse deployment target: %w", err)
		}
		opProgramSvcUrl := cliCtx.String(OpProgramSvcUrlFlag.Name)

		var preStateBuilder pipeline.PreStateBuilder
		if opProgramSvcUrl != "" {
			preStateBuilder = prestate.NewPrestateBuilderClient(opProgramSvcUrl)
		}

		ctx := ctxinterrupt.WithCancelOnInterrupt(cliCtx.Context)

		if err := Apply(ctx, ApplyConfig{
			L1RPCUrl:         l1RPCUrl,
			Workdir:          workdir,
			PrivateKey:       privateKey,
			DeploymentTarget: depTarget,
			Logger:           l,
			CacheDir:         cacheDir,
			PreStateBuilder:  preStateBuilder,
		}); err != nil {
			return err
		}

		if !cliCtx.Bool(AutoVerifyFlag.Name) {
			return nil
		}

		stateFile := fmt.Sprintf("%s/state.json", workdir)
		chainID, err := ChainIDFromRPC(ctx, l1RPCUrl)
		if err != nil {
			return fmt.Errorf("failed to get chain ID: %w", err)
		}

		intent, err := pipeline.ReadIntent(workdir)
		if err != nil {
			return fmt.Errorf("failed to read intent: %w", err)
		}

		return verify.AutoVerify(
			ctx,
			l,
			l1RPCUrl,
			chainID.Uint64(),
			stateFile,
			intent.L1ContractsLocator,
			cliCtx.String(VerifierTypeFlagName),
			cliCtx.String(VerifierUrlFlagName),
			cliCtx.String(VerifierAPIKeyFlagName),
		)
	}
}

func Apply(ctx context.Context, cfg ApplyConfig) error {
	if err := cfg.Check(); err != nil {
		return fmt.Errorf("invalid config for apply: %w", err)
	}

	intent, err := pipeline.ReadIntent(cfg.Workdir)
	if err != nil {
		return fmt.Errorf("failed to read intent: %w", err)
	}

	st, err := pipeline.ReadState(cfg.Workdir)
	if err != nil {
		return fmt.Errorf("failed to read state: %w", err)
	}

	if err := ApplyPipeline(ctx, ApplyPipelineOpts{
		L1RPCUrl:           cfg.L1RPCUrl,
		DeploymentTarget:   cfg.DeploymentTarget,
		DeployerPrivateKey: cfg.privateKeyECDSA,
		Intent:             intent,
		State:              st,
		Logger:             cfg.Logger,
		StateWriter:        pipeline.WorkdirStateWriter(cfg.Workdir),
		CacheDir:           cfg.CacheDir,
		PreStateBuilder:    cfg.PreStateBuilder,
	}); err != nil {
		return err
	}

	return nil
}

type pipelineStage struct {
	name  string
	apply func() error
}

type ApplyPipelineOpts struct {
	L1RPCUrl           string
	DeploymentTarget   DeploymentTarget
	DeployerPrivateKey *ecdsa.PrivateKey
	Intent             *state.Intent
	State              *state.State
	Logger             log.Logger
	StateWriter        pipeline.StateWriter
	CacheDir           string
	PreStateBuilder    pipeline.PreStateBuilder
}

func checkGenesisInputs(intent *state.Intent, st *state.State, deployer common.Address) error {
	// Forge starts with empty L1 allocs. Reusing deployment records would skip
	// contracts and overwrite the saved state with an incomplete genesis.
	// A CREATE2 salt alone is safe to reuse before the first deployment.
	if st == nil || len(st.Chains) != 0 || st.SuperchainDeployment != nil || st.ImplementationsDeployment != nil ||
		st.L1StateDump != nil || st.L1DevGenesis != nil || st.AppliedIntent != nil {
		return fmt.Errorf("genesis requires fresh deployment state: initialize a new workdir instead of reusing state.json")
	}

	// The deployer is removed from the genesis after the last script. Its CREATE
	// nonce cannot be reset safely on a funded account (upstream OP #24173).
	if intent.L1DevGenesisParams != nil {
		if _, ok := intent.L1DevGenesisParams.Prefund[deployer]; ok {
			return fmt.Errorf("l1DevGenesisParams.prefund has an entry for the deployer %s, whose account a genesis apply removes from the L1 genesis; prefund another account instead", deployer)
		}
	}
	return nil
}

func ApplyPipeline(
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
		if err := checkGenesisInputs(intent, st, deployer); err != nil {
			return err
		}
	}
	games, err := requiredGameScripts(intent)
	if err != nil {
		return err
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

	if err := pipeline.PreflightL2Genesis(ctx, intent, bundle, st, false); err != nil {
		return err
	}

	var l1Client *ethclient.Client
	var live *opcm.ForgeLive
	var genesis *forge.GenesisState
	var opcmScripts *opcm.Scripts
	switch opts.DeploymentTarget {
	case DeploymentTargetLive:
		live, err = opcm.NewForgeLive(ctx, bundle.L1, opts.L1RPCUrl, opts.DeployerPrivateKey, opts.Logger)
		if err != nil {
			return fmt.Errorf("prepare Forge deployment: %w", err)
		}
		defer live.Close()
		l1Client = live.Client
		opcmScripts, err = opcm.NewLiveScripts(ctx, live, games)
	case DeploymentTargetGenesis:
		genesis = forge.NewGenesisState(deployer, intent.L1ChainID, true)
		runner, errBundle := forge.NewGenesisBundle(ctx, bundle.L1, genesis)
		if errBundle != nil {
			return fmt.Errorf("prepare L1 genesis: %w", errBundle)
		}
		opcmScripts, err = opcm.NewGenesisScripts(ctx, runner, bundle.L1, games)
	default:
		return fmt.Errorf("invalid deployment target: '%s'", opts.DeploymentTarget)
	}
	if err != nil {
		return fmt.Errorf("load OPCM scripts: %w", err)
	}

	pEnv := &pipeline.Env{
		StateWriter: opts.StateWriter,
		Genesis:     genesis,
		Live:        live,
		L1Client:    l1Client,
		Logger:      opts.Logger,
		Deployer:    deployer,
		Scripts:     opcmScripts,
	}

	pline := []pipelineStage{
		{"init", func() error {
			if opts.DeploymentTarget == DeploymentTargetGenesis {
				return pipeline.InitGenesisStrategy(pEnv, intent, st)
			}
			return pipeline.InitLiveStrategy(ctx, pEnv, intent, st)
		}},
		{"deploy-superchain", func() error {
			return pipeline.DeploySuperchain(pEnv, intent, st)
		}},
		{"deploy-implementations", func() error {
			return pipeline.DeployImplementations(pEnv, intent, st)
		}},
	}

	// Deploy all OP Chains first.
	for _, chain := range intent.Chains {
		chainID := chain.ID
		pline = append(pline, pipelineStage{
			fmt.Sprintf("deploy-opchain-%s", chainID.Hex()),
			func() error {
				return pipeline.DeployOPChain(pEnv, intent, st, chainID)
			},
		}, pipelineStage{
			fmt.Sprintf("deploy-alt-da-%s", chainID.Hex()),
			func() error {
				return pipeline.DeployAltDA(pEnv, intent, st, chainID)
			},
		}, pipelineStage{
			fmt.Sprintf("deploy-additional-dispute-games-%s", chainID.Hex()),
			func() error {
				return pipeline.DeployAdditionalDisputeGames(pEnv, intent, st, chainID)
			},
		}, pipelineStage{
			fmt.Sprintf("generate-l2-genesis-%s", chainID.Hex()),
			func() error {
				return pipeline.GenerateL2Genesis(ctx, pEnv, intent, bundle, st, chainID)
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
				return pipeline.PreinstallL1DevGenesis(pEnv, intent, st)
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

// Only bind the VM scripts needed by the selected chains. An unsupported
// game must fail before any script can submit a transaction.
func requiredGameScripts(intent *state.Intent) (opcm.GameScripts, error) {
	var scripts opcm.GameScripts
	for _, chain := range intent.Chains {
		for _, game := range chain.AdditionalDisputeGames {
			switch game.VMType {
			case state.VMTypeAlphabet:
				scripts.Alphabet = true
			case state.VMTypeCannon, state.VMTypeCannonNext:
				scripts.MIPS = true
			default:
				return scripts, fmt.Errorf("unsupported VM type: %v", game.VMType)
			}
		}
	}
	return scripts, nil
}
