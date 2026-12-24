package oracle

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"

	kms "cloud.google.com/go/kms/apiv1"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/log"
	"google.golang.org/api/option"

	ometrics "github.com/ethereum-optimism/optimism/gas-oracle/metrics"
	"github.com/ethereum-optimism/optimism/op-service/hsm"
)

// newTransactOpts initializes the signing backend once. Each update gets its
// own options and the remote signature uses that update's deadline.
func newTransactOpts(lifetime context.Context, cfg *Config, awsSigner *hsm.AWSKMSSigner) (func(context.Context) *bind.TransactOpts, error) {
	if cfg.L2ChainID == nil {
		return nil, errNoChainID
	}
	var from common.Address
	var sign func(context.Context, common.Address, *types.Transaction) (*types.Transaction, error)
	switch {
	case cfg.useAWSKMS():
		if awsSigner == nil {
			return nil, errors.New("aws kms signer is not initialized")
		}
		from = awsSigner.Address()
		awsSign := awsSigner.TxSignerFn(cfg.L2ChainID)
		sign = func(ctx context.Context, addr common.Address, tx *types.Transaction) (*types.Transaction, error) {
			ctx, cancel := context.WithTimeout(ctx, hsm.DefaultAWSKMSTimeout)
			defer cancel()
			return awsSign(ctx, addr, tx)
		}
	case cfg.EnableHsm:
		credentials, err := hex.DecodeString(cfg.HsmCreden)
		if err != nil {
			return nil, fmt.Errorf("decode GCP credentials: %w", err)
		}
		// --hsm-creden is trusted operator input. Do not load RPC-supplied credentials.
		client, err := kms.NewKeyManagementClient(lifetime, option.WithCredentialsJSON(credentials)) //nolint:staticcheck // SA1019: preserve legacy GCP credential types.
		if err != nil {
			return nil, fmt.Errorf("initialize GCP signer: %w", err)
		}
		context.AfterFunc(lifetime, func() { client.Close() })
		from = common.HexToAddress(cfg.HsmAddress)
		key := &hsm.ManagedKey{KeyName: cfg.HsmAPIName, EthereumAddr: from, Gclient: client}
		signer := types.LatestSignerForChainID(cfg.L2ChainID)
		sign = func(ctx context.Context, addr common.Address, tx *types.Transaction) (*types.Transaction, error) {
			return key.NewEthereumSigner(ctx, signer)(addr, tx)
		}
	default:
		if cfg.PrivateKey == nil {
			return nil, errNoPrivateKey
		}
		opts, err := bind.NewKeyedTransactorWithChainID(cfg.PrivateKey, cfg.L2ChainID)
		if err != nil {
			return nil, err
		}
		from = opts.From
		sign = func(_ context.Context, addr common.Address, tx *types.Transaction) (*types.Transaction, error) {
			return opts.Signer(addr, tx)
		}
	}

	return func(ctx context.Context) *bind.TransactOpts {
		return &bind.TransactOpts{
			From: from, Context: ctx, NoSend: true,
			Signer: func(addr common.Address, tx *types.Transaction) (*types.Transaction, error) {
				return sign(ctx, addr, tx)
			},
		}
	}, nil
}

func (g *GasPriceOracle) updateTokenRatio(ctx context.Context, opts *bind.TransactOpts) error {
	call := &bind.CallOpts{Context: ctx}
	lastTokenRatio, err := g.contract.TokenRatio(call)
	if err != nil {
		return fmt.Errorf("read tokenRatio: %w", err)
	}
	l1BaseFee, err := g.contract.L1BaseFee(call)
	if err != nil {
		return fmt.Errorf("read L1BaseFee: %w", err)
	}
	feeScalar, err := g.contract.Scalar(call)
	if err != nil {
		return fmt.Errorf("read Scalar: %w", err)
	}
	// Update fee scalar & l1 base fee metrics
	ometrics.UpdateFeeScalar(feeScalar.Int64())
	ometrics.UpdateL1BaseFee(l1BaseFee.Int64())

	// NOTE this will return base multiple with coin ratio
	quote, ready := g.tokenRatio.LatestQuote()
	if !ready {
		log.Warn("Skipping tokenRatio update while waiting for the first valid market quote", "onchainTokenRatio", lastTokenRatio)
		return nil
	}
	latestRatio := quote * g.config.TokenRatioScalar
	if latestRatio < 1 || latestRatio >= math.Exp2(64) {
		return fmt.Errorf("scaled token ratio out of uint64 range: %g", latestRatio)
	}
	onchainRatio := uint64(latestRatio)
	ometrics.UpdateTokenRatio(quote)
	ometrics.UpdateTokenRatioWithScalar(latestRatio)
	if !isDifferenceSignificant(lastTokenRatio.Uint64(), onchainRatio, g.config.TokenRatioSignificanceFactor) {
		log.Warn("non significant tokenRatio update", "former", lastTokenRatio, "current", latestRatio)
		return nil
	}

	// Use the configured gas price if it is set,
	// otherwise use gas estimation
	if g.config.GasPrice != nil {
		opts.GasPrice = g.config.GasPrice
	} else {
		gasPrice, err := g.l2Backend.SuggestGasPrice(opts.Context)
		if err != nil {
			return fmt.Errorf("suggest gas price: %w", err)
		}
		opts.GasPrice = gasPrice
	}
	// set L1BaseFee to base fee + tip cap, to cover rollup tip cap
	tx, err := g.contract.SetTokenRatio(opts, new(big.Int).SetUint64(onchainRatio))
	if err != nil {
		return fmt.Errorf("build setTokenRatio transaction: %w", err)
	}
	log.Info("updating tokenRatio", "tx.gasPrice", tx.GasPrice(), "tx.gasLimit", tx.Gas(),
		"tx.data", hexutil.Encode(tx.Data()), "tx.to", tx.To().Hex(), "tx.nonce", tx.Nonce())
	if err := g.l2Backend.SendTransaction(ctx, tx); err != nil {
		return fmt.Errorf("broadcast setTokenRatio %s: %w", tx.Hash(), err)
	}
	log.Info("TokenRatio transaction already sent", "hash", tx.Hash().Hex(), "tokenRatio", onchainRatio)
	ometrics.UpdateTokenRatioOnchain(latestRatio)

	if g.config.WaitForReceipt {
		// Wait for the receipt
		receipt, err := waitForReceipt(ctx, g.l2Backend, tx)
		if err != nil {
			return fmt.Errorf("wait for receipt %s: %w", tx.Hash(), err)
		}

		log.Info("TokenRatio transaction confirmed", "hash", tx.Hash().Hex(),
			"gasUsed", receipt.GasUsed, "blockNumber", receipt.BlockNumber)
	}
	return nil
}
