package main

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/urfave/cli/v2"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-core/eip1559"
	"github.com/ethereum-optimism/optimism/op-core/fees"
	"github.com/ethereum-optimism/optimism/op-core/predeploys"
	"github.com/ethereum-optimism/optimism/op-e2e/mantlebindings"
	op_service "github.com/ethereum-optimism/optimism/op-service"
	"github.com/ethereum-optimism/optimism/op-service/cliapp"
	"github.com/ethereum-optimism/optimism/op-service/client"
	"github.com/ethereum-optimism/optimism/op-service/ctxinterrupt"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum-optimism/optimism/op-service/txmgr"
	"github.com/ethereum-optimism/optimism/op-service/txmgr/metrics"
)

func main() {
	app := cli.NewApp()
	app.Name = "check-jovian"
	app.Usage = "Check the Mantle Arsia upgrade."
	app.Description = "Check the Mantle Arsia upgrade."
	app.Action = func(c *cli.Context) error {
		return errors.New("see sub-commands")
	}
	app.Writer = os.Stdout
	app.ErrWriter = os.Stderr
	app.Commands = []*cli.Command{
		{
			Name: "contracts",
			Subcommands: []*cli.Command{
				makeCommand("gpo", checkGPO),
				makeCommand("l1block", checkL1Block),
			},
		},
		makeCommand("block", checkBlock),
		makeCommand("extra-data", checkExtraData),
		makeCommand("all", checkAll),
	}

	err := app.Run(os.Args)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Application failed: %v\n", err)
		os.Exit(1)
	}
}

type actionEnv struct {
	log        log.Logger
	l2         *ethclient.Client
	l2Source   *sources.EthClient
	l2endpoint string
	secretKey  string
}

type CheckAction func(ctx context.Context, env *actionEnv) error

var (
	prefix     = "CHECK_JOVIAN"
	EndpointL2 = &cli.StringFlag{
		Name:    "l2",
		Usage:   "L2 execution RPC endpoint",
		EnvVars: op_service.PrefixEnvVar(prefix, "L2"),
		Value:   "http://localhost:9545",
	}
	SecretKeyFlag = &cli.StringFlag{
		Name:    "secret-key",
		Usage:   "hex encoded secret key for sending a test tx (optional)",
		EnvVars: op_service.PrefixEnvVar(prefix, "SECRET_KEY"),
		Value:   "",
	}
)

func makeFlags() []cli.Flag {
	flags := []cli.Flag{
		EndpointL2,
		SecretKeyFlag,
	}
	return append(flags, oplog.CLIFlags(prefix)...)
}

func makeCommand(name string, fn CheckAction) *cli.Command {
	return &cli.Command{
		Name:   name,
		Action: makeCommandAction(fn),
		Flags:  cliapp.ProtectFlags(makeFlags()),
	}
}

func makeCommandAction(fn CheckAction) func(c *cli.Context) error {
	return func(c *cli.Context) error {
		logCfg := oplog.ReadCLIConfig(c)
		logger := oplog.NewLogger(c.App.Writer, logCfg)

		c.Context = ctxinterrupt.WithCancelOnInterrupt(c.Context)
		l2Cl, err := ethclient.DialContext(c.Context, c.String(EndpointL2.Name))
		if err != nil {
			return fmt.Errorf("failed to dial L2 RPC: %w", err)
		}
		defer l2Cl.Close()
		// Full L2 payloads may exceed the default RPC timeout.
		rpcClient := client.NewBaseRPCClient(l2Cl.Client(), client.WithCallTimeout(time.Minute))
		l2Source, err := sources.NewEthClient(rpcClient, logger, nil, sources.DefaultEthClientConfig(10))
		if err != nil {
			return fmt.Errorf("create L2 source client: %w", err)
		}
		secretKey := c.String(SecretKeyFlag.Name)
		if secretKey != "" {
			// Normalize possible 0x prefix
			secretKey = strings.TrimPrefix(secretKey, "0x")
		}
		if err := fn(c.Context, &actionEnv{
			log:        logger,
			l2:         l2Cl,
			l2Source:   l2Source,
			l2endpoint: c.String(EndpointL2.Name),
			secretKey:  secretKey,
		}); err != nil {
			return fmt.Errorf("command error: %w", err)
		}
		return nil
	}
}

// checkGPO checks that GasPriceOracle.isArsia returns true
func checkGPO(ctx context.Context, env *actionEnv) error {
	cl, err := mantlebindings.NewGasPriceOracleCaller(predeploys.GasPriceOracleAddr, env.l2)
	if err != nil {
		return fmt.Errorf("failed to create bindings around GasPriceOracle contract: %w", err)
	}
	isArsia, err := cl.IsArsia(&bind.CallOpts{Context: ctx})
	if err != nil {
		return fmt.Errorf("failed to get Arsia status: %w", err)
	}
	if !isArsia {
		return fmt.Errorf("GPO is not set to Arsia")
	}
	env.log.Info("GasPriceOracle test: success", "isArsia", isArsia)
	return nil
}

// checkL1Block checks that L1Block.DAFootprintGasScalar returns a number
func checkL1Block(ctx context.Context, env *actionEnv) error {
	cl, err := mantlebindings.NewL1BlockCaller(predeploys.L1BlockAddr, env.l2)
	if err != nil {
		return fmt.Errorf("failed to create bindings around L1Block contract: %w", err)
	}
	daFootprintGasScalar, err := cl.DaFootprintGasScalar(&bind.CallOpts{Context: ctx})
	if err != nil {
		return fmt.Errorf("failed to get DA footprint gas scalar from L1Block contract: %w", err)
	}
	if daFootprintGasScalar == 0 {
		return fmt.Errorf("DA footprint gas scalar is set to 0 in L1Block contract, which should not be possible with Arsia")
	}
	env.log.Info("L1Block test: success", "daFootprintGasScalar", daFootprintGasScalar)
	return nil
}

// checkBlock checks that a block uses the blobGasUsed field correctly. It can be inconclusive if
// there are no user transactions in the block.
// If a secret key is provided, it will attempt to send a tx-to-self on L2, wait for it to be mined,
// then use the block containing that tx as the block to check.
func checkBlock(ctx context.Context, env *actionEnv) error {
	var err error
	var latest *eth.ExecutionPayloadEnvelope

	// If a secret key was provided, attempt to send a tx-to-self and wait for it to be mined.
	if env.secretKey != "" {
		env.log.Info("secret key provided - attempting to send tx-to-self and wait for inclusion")

		cfg := txmgr.NewCLIConfig(env.l2endpoint, txmgr.DefaultBatcherFlagValues)
		cfg.PrivateKey = env.secretKey
		t, err := txmgr.NewSimpleTxManager("check-jovian", env.log.With("component", "txmgr"), new(metrics.NoopTxMetrics), cfg)
		if err != nil {
			return fmt.Errorf("failed to create tx manager: %w", err)
		}
		defer t.Close()
		fromAddr := t.From()

		receipt, err := t.Send(ctx, txmgr.TxCandidate{
			To:    &fromAddr, // Send to self
			Value: big.NewInt(0),
		})
		if err != nil {
			return fmt.Errorf("error waiting for tx to be mined: %w", err)
		}
		if receipt == nil {
			return fmt.Errorf("tx mined receipt was nil")
		}

		env.log.Info("tx mined", "txHash", receipt.TxHash.Hex(), "blockNumber", receipt.BlockNumber, "blobGasUsed", receipt.BlobGasUsed)

		if receipt.BlobGasUsed == 0 {
			return fmt.Errorf("receipt.BlobGasUsed was zero (required with Arsia)")
		}

		// Fetch the block that contained the receipt
		latest, err = env.l2Source.PayloadByHash(ctx, receipt.BlockHash)
		if err != nil {
			return fmt.Errorf("failed to fetch block containing tx: %w", err)
		}
	} else {
		latest, err = env.l2Source.PayloadByLabel(ctx, eth.Unsafe)
		if err != nil {
			return fmt.Errorf("failed to get latest block: %w", err)
		}
	}

	return verifyFootprint(env.log, latest.ExecutionPayload)
}

func verifyFootprint(logger log.Logger, payload *eth.ExecutionPayload) error {
	if payload.BlobGasUsed == nil {
		return fmt.Errorf("block %d has nil BlobGasUsed field", payload.BlockNumber)
	}
	expected, err := fees.CalcDAFootprint(payload.Transactions)
	if err != nil {
		return fmt.Errorf("failed to calculate DA footprint for block %d: %w", payload.BlockNumber, err)
	}
	actual := uint64(*payload.BlobGasUsed)
	if expected != actual {
		return fmt.Errorf("expected DA footprint %d stored in header.blobGasUsed but got %d", expected, actual)
	}
	if actual == 0 {
		logger.Warn("Zero DA footprint is inconclusive for activation", "blockNumber", payload.BlockNumber)
	} else {
		logger.Info("Block DA footprint matches", "blockNumber", payload.BlockNumber, "blobGasUsed", actual)
	}
	return nil
}

// checkExtraData validates that the block header has the correct Jovian extra data format
func checkExtraData(ctx context.Context, env *actionEnv) error {
	latest, err := env.l2.HeaderByNumber(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to get latest block: %w", err)
	}

	extra := latest.Extra

	if err := eip1559.ValidateMinBaseFeeExtraData(extra); err != nil {
		return fmt.Errorf("invalid extraData format: %w", err)
	}

	denominator, elasticity, minBaseFee := eip1559.DecodeMinBaseFeeExtraData(extra)

	env.log.Info("ExtraData format test: success",
		"blockNumber", latest.Number,
		"version", extra[0],
		"denominator", denominator,
		"elasticity", elasticity,
		"minBaseFee", *minBaseFee)
	return nil
}

// checkAll runs all Arsia checks
func checkAll(ctx context.Context, env *actionEnv) error {
	env.log.Info("starting Arsia checks")

	if err := checkGPO(ctx, env); err != nil {
		return fmt.Errorf("failed: GPO contract error: %w", err)
	}
	if err := checkL1Block(ctx, env); err != nil {
		return fmt.Errorf("failed: L1Block contract error: %w", err)
	}
	if err := checkBlock(ctx, env); err != nil {
		return fmt.Errorf("failed: block header error: %w", err)
	}
	if err := checkExtraData(ctx, env); err != nil {
		return fmt.Errorf("failed: extra data format error: %w", err)
	}

	env.log.Info("completed all tests successfully!")

	return nil
}
