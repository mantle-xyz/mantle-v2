package oracle

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"

	"github.com/ethereum-optimism/optimism/op-service/retry"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/gas-oracle/bindings"
	"github.com/ethereum-optimism/optimism/gas-oracle/tokenratio"
	"github.com/ethereum-optimism/optimism/op-service/hsm"
)

var (
	// errInvalidSigningKey represents the error when the signing key used
	// is not the Owner of the contract and therefore cannot update the gasprice
	errInvalidSigningKey = errors.New("invalid signing key")
	// errNoChainID represents the error when the chain id is not provided
	// and it cannot be remotely fetched
	errNoChainID = errors.New("no chain id provided")
	// errNoPrivateKey represents the error when the private key is not provided to
	// the application
	errNoPrivateKey = errors.New("no private key provided")
	// errWrongChainID represents the error when the configured chain id is not
	// correct
	errWrongChainID = errors.New("wrong chain id provided")
)

// GasPriceOracle manages a hot key that can update the L2 Gas Price
type GasPriceOracle struct {
	l1ChainID *big.Int
	l2ChainID *big.Int
	ctx       context.Context
	cancel    context.CancelFunc
	contract  *bindings.GasPriceOracle
	l2Backend DeployContractBackend

	tokenRatio *tokenratio.Client
	config     *Config
	makeOpts   func(context.Context) *bind.TransactOpts
}

// Start runs the GasPriceOracle
func (g *GasPriceOracle) Start() error {
	if g.config.L1ChainID == nil {
		return fmt.Errorf("layer-one: %w", errNoChainID)
	}
	if g.config.L2ChainID == nil {
		return fmt.Errorf("layer-two: %w", errNoChainID)
	}
	var address common.Address
	if !g.config.EnableHsm {
		if g.config.PrivateKey == nil {
			return errNoPrivateKey
		}
		address = crypto.PubkeyToAddress(g.config.PrivateKey.PublicKey)
	} else {
		address = common.HexToAddress(g.config.HsmAddress)
	}

	log.Info("Starting Gas Price Oracle", "l1-chain-id", g.l1ChainID,
		"l2-chain-id", g.l2ChainID, "address", address.Hex())

	go g.TokenRatioLoop()

	return nil
}

func (g *GasPriceOracle) Stop() {
	g.cancel()
}

func (g *GasPriceOracle) Wait() {
	<-g.ctx.Done()
}

// ensure makes sure that the configured private key is the operator
// of the `GasPriceOracle`. If it is not the operator, then it will
// not be able to make updates to the token ratio.
func (g *GasPriceOracle) ensure(ctx context.Context) error {
	operator, err := readStartupValue(ctx, "L2 operator", func(ctx context.Context) (common.Address, error) {
		return g.contract.Operator(&bind.CallOpts{Context: ctx})
	})
	if err != nil {
		return err
	}
	var address common.Address
	if g.config.EnableHsm {
		address = common.HexToAddress(g.config.HsmAddress)
	} else {
		address = crypto.PubkeyToAddress(g.config.PrivateKey.PublicKey)
	}
	if address != operator {
		log.Error("Signing key does not match contract operator", "signer", address.Hex(), "operator", operator.Hex())
		return errInvalidSigningKey
	}
	return nil
}

const (
	rpcTimeout    = 10 * time.Second
	updateTimeout = 30 * time.Second
)

func (g *GasPriceOracle) TokenRatioLoop() {
	timer := time.NewTicker(time.Duration(g.config.TokenRatioEpochLengthSeconds) * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			ctx, cancel := context.WithTimeout(g.ctx, updateTimeout)
			err := g.updateTokenRatio(ctx, g.makeOpts(ctx))
			cancel()
			if err != nil {
				log.Error("cannot update tokenRatio", "message", err)
			}
		case <-g.ctx.Done():
			return
		}
	}
}

// NewGasPriceOracle creates a new GasPriceOracle based on a Config
func NewGasPriceOracle(cfg *Config) (_ *GasPriceOracle, err error) {
	if err := cfg.CheckSigner(); err != nil {
		return nil, fmt.Errorf("invalid signer config: %w", err)
	}

	if !(cfg.TokenRatioScalar > 0) || math.IsInf(cfg.TokenRatioScalar, 0) {
		return nil, errors.New("token ratio scalar must be positive and finite")
	}
	if cfg.TokenRatioEpochLengthSeconds == 0 || cfg.TokenRatioEpochLengthSeconds > uint64(math.MaxInt64/int64(time.Second)) {
		return nil, errors.New("invalid token ratio epoch length")
	}
	startup, stopStartup := context.WithTimeout(context.Background(), 90*time.Second)
	defer stopStartup()
	backends, err := dialBackends(startup, cfg.EthereumHttpUrl, cfg.LayerTwoHttpUrl)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	context.AfterFunc(ctx, func() {
		backends.l1Client.Close()
		backends.l2Client.Close()
	})
	defer func() {
		if err != nil {
			cancel()
		}
	}()

	l2ChainID, err := readStartupValue(startup, "L2 chain ID", backends.l2Client.ChainID)
	if err != nil {
		return nil, err
	}
	l1ChainID, err := readStartupValue(startup, "L1 chain ID", backends.l1Client.ChainID)
	if err != nil {
		return nil, err
	}

	address := cfg.GasPriceOracleAddress
	contract, err := bindings.NewGasPriceOracle(address, backends.l2Client)
	if err != nil {
		return nil, err
	}

	// Fetch the current gas price to use as the current price
	currentPrice, err := readStartupValue(startup, "L2 gasPrice", func(ctx context.Context) (*big.Int, error) {
		return contract.GasPrice(&bind.CallOpts{Context: ctx})
	})
	if err != nil {
		return nil, err
	}

	// Create a gas pricer for the gas price updater
	log.Info("Creating GasPricer", "currentPrice", currentPrice)

	if cfg.L2ChainID != nil {
		if cfg.L2ChainID.Cmp(l2ChainID) != 0 {
			return nil, fmt.Errorf("%w: L2: configured with %d and got %d",
				errWrongChainID, cfg.L2ChainID, l2ChainID)
		}
	} else {
		cfg.L2ChainID = l2ChainID
	}

	if cfg.L1ChainID != nil {
		if cfg.L1ChainID.Cmp(l1ChainID) != 0 {
			return nil, fmt.Errorf("%w: L1: configured with %d and got %d",
				errWrongChainID, cfg.L1ChainID, l1ChainID)
		}
	} else {
		cfg.L1ChainID = l1ChainID
	}

	if !cfg.EnableHsm && cfg.PrivateKey == nil {
		return nil, errNoPrivateKey
	}

	log.Info("Creating GasPriceUpdater")

	gpo := GasPriceOracle{
		l2ChainID: l2ChainID,
		l1ChainID: l1ChainID,
		ctx:       ctx,
		cancel:    cancel,
		contract:  contract,
		config:    cfg,
		l2Backend: backends.l2Client,
	}

	// Initialize the AWS KMS signer synchronously so that configuration, permission
	// and address problems fail startup instead of the background update loop.
	var awsSigner *hsm.AWSKMSSigner
	if cfg.useAWSKMS() {
		signer, err := hsm.NewAWSKMSSigner(startup, hsm.AWSKMSConfig{
			KeyARN:          cfg.AWSKMSKeyID,
			ExpectedAddress: cfg.HsmAddress,
			Timeout:         hsm.DefaultAWSKMSTimeout,
			Logger:          log.Root(),
		})
		if err != nil {
			return nil, fmt.Errorf("could not init aws kms signer: %w", err)
		}
		awsSigner = signer
	}

	if err := gpo.ensure(startup); err != nil {
		return nil, err
	}

	gpo.makeOpts, err = newTransactOpts(ctx, cfg, awsSigner)
	if err != nil {
		return nil, err
	}

	onchain, err := readStartupValue(startup, "L2 tokenRatio", func(ctx context.Context) (*big.Int, error) {
		return contract.TokenRatio(&bind.CallOpts{Context: ctx})
	})
	if err != nil {
		return nil, err
	}
	value, _ := onchain.Float64()
	baseline := value / cfg.TokenRatioScalar
	if math.IsInf(baseline, 0) {
		return nil, errors.New("invalid on-chain token ratio baseline")
	}
	gpo.tokenRatio = tokenratio.NewClientWithBaseline(ctx, cfg.TokenRatioCexURL, cfg.TokenRatioDexURL, cfg.TokenRatioUpdateFrequencySecond, baseline)
	if gpo.tokenRatio == nil {
		return nil, errors.New("invalid token price client")
	}
	return &gpo, nil
}

// Retry transient startup failures within the overall startup deadline.
func readStartupValue[T any](ctx context.Context, name string, read func(context.Context) (T, error)) (T, error) {
	value, err := retry.Do(ctx, 91, retry.Fixed(time.Second), func() (T, error) {
		request, cancel := context.WithTimeout(ctx, rpcTimeout)
		defer cancel()
		value, err := read(request)
		if err != nil {
			log.Warn("startup RPC failed", "operation", name, "err", err)
		}
		return value, err
	})
	if err != nil {
		return value, fmt.Errorf("%s: %w", name, err)
	}
	return value, nil
}
