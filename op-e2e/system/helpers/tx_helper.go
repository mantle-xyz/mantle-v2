package helpers

import (
	"context"
	"crypto/ecdsa"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum-optimism/optimism/op-e2e/system/e2esys"
	"github.com/holiman/uint256"

	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/wait"

	"github.com/ethereum-optimism/optimism/op-e2e/bindings"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/transactions"
	"github.com/ethereum-optimism/optimism/op-e2e/mantlebindings"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/stretchr/testify/require"
)

// BVMETHBalance returns the ETH token balance on Mantle. BalanceAt reports native MNT.
func BVMETHBalance(ctx context.Context, client *ethclient.Client, account common.Address) (*big.Int, error) {
	token, err := bindings.NewERC20Caller(common.HexToAddress("0xdEAddEaDdeadDEadDEADDEAddEADDEAddead1111"), client)
	if err != nil {
		return nil, err
	}
	return token.BalanceOf(&bind.CallOpts{Context: ctx}, account)
}

// SendDepositTx creates and sends an ETH deposit through the Mantle portal.
// The L1 transaction, including sender, is configured by the l1Opts param.
// The L2 transaction options can be configured by modifying the DepositTxOps value supplied to applyL2Opts
// Will verify that the transaction is included with the expected status on L1 and L2
// Returns the receipt of the L2 transaction
func SendDepositTx(t *testing.T, cfg e2esys.SystemConfig, l1Client *ethclient.Client, l2Client *ethclient.Client, l1Opts *bind.TransactOpts, applyL2Opts DepositTxOptsFn) *types.Receipt {
	l2Opts := defaultDepositTxOpts(l1Opts)
	if applyL2Opts != nil {
		applyL2Opts(l2Opts)
	}

	// Find deposit contract
	depositContract, err := mantlebindings.NewOptimismPortal(cfg.L1Deployments.OptimismPortalProxy, l1Client)
	require.NoError(t, err)

	// Finally send TX
	// Add 10% padding for the L1 gas limit because the estimation process can be affected by the 1559 style cost scale
	// for buying L2 gas in the portal contracts.
	tx, err := transactions.PadGasEstimate(l1Opts, 1.1, func(opts *bind.TransactOpts) (*types.Transaction, error) {
		return depositContract.DepositTransaction(opts, l2Opts.Value, common.Big0, l2Opts.ToAddr, common.Big0, l2Opts.GasLimit, l2Opts.IsCreation, l2Opts.Data)
	})
	require.NoError(t, err, "with deposit tx")
	t.Logf("SendDepositTx: transaction sent: %v", tx.Hash())

	// Wait for transaction on L1
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	l1Receipt, err := wait.ForReceiptOK(ctx, l1Client, tx.Hash())
	require.NoError(t, err, "Waiting for deposit tx on L1")
	t.Logf("SendDepositTx: included on L1")

	// Wait for transaction to be included on L2
	deposits, err := derive.UserDeposits([]*types.Receipt{l1Receipt}, cfg.L1Deployments.OptimismPortalProxy)
	require.NoError(t, err, "Could not reconstruct L2 deposit")
	require.Len(t, deposits, 1)
	l2Receipt, err := wait.ForReceipt(ctx, l2Client, deposits[0].Hash(), l2Opts.ExpectedStatus)
	require.NoError(t, err, "Waiting for deposit tx on L2")
	t.Logf("SendDepositTx: arrived on L2")
	return l2Receipt
}

type DepositTxOptsFn func(l2Opts *DepositTxOpts)

type DepositTxOpts struct {
	ToAddr         common.Address
	Value          *big.Int
	GasLimit       uint64
	IsCreation     bool
	Data           []byte
	ExpectedStatus uint64
}

func defaultDepositTxOpts(opts *bind.TransactOpts) *DepositTxOpts {
	value := opts.Value
	if value == nil {
		value = common.Big0
	}
	return &DepositTxOpts{
		ToAddr:         opts.From,
		Value:          value,
		GasLimit:       1_000_000,
		IsCreation:     false,
		Data:           nil,
		ExpectedStatus: types.ReceiptStatusSuccessful,
	}
}

// SendL2Tx creates and sends a transaction.
// The supplied privKey is used to specify the account to send from and the transaction is sent to the supplied l2Client
// Transaction options and expected status can be configured in the applyTxOpts function by modifying the supplied TxOpts
// Will verify that the transaction is included with the expected status on l2Client and any clients added to TxOpts.VerifyClients
func SendL2TxWithID(t *testing.T, chainID *big.Int, l2Client *ethclient.Client, privKey *ecdsa.PrivateKey, applyTxOpts TxOptsFn) *types.Receipt {
	opts := defaultTxOpts()
	applyTxOpts(opts)
	tx := types.MustSignNewTx(privKey, types.LatestSignerForChainID(chainID), &types.DynamicFeeTx{
		ChainID:   chainID,
		Nonce:     opts.Nonce, // Already have deposit
		To:        opts.ToAddr,
		Value:     opts.Value,
		GasTipCap: opts.GasTipCap,
		GasFeeCap: opts.GasFeeCap,
		Gas:       opts.Gas,
		Data:      opts.Data,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := l2Client.SendTransaction(ctx, tx)
	require.NoError(t, err, "Sending L2 tx")

	receipt, err := wait.ForReceiptOK(ctx, l2Client, tx.Hash())
	require.NoError(t, err, "Waiting for L2 tx")
	require.Equal(t, opts.ExpectedStatus, receipt.Status, "TX should have expected status")

	for i, client := range opts.VerifyClients {
		t.Logf("Waiting for tx %v on verification client %d", tx.Hash(), i)
		receiptVerif, err := wait.ForReceiptOK(ctx, client, tx.Hash())
		require.NoErrorf(t, err, "Waiting for L2 tx on verification client %d", i)
		require.Equalf(t, receipt, receiptVerif, "Receipts should be the same on sequencer and verification client %d", i)
	}
	return receipt
}

func SendL2Tx(t *testing.T, cfg e2esys.SystemConfig, l2Client *ethclient.Client, privKey *ecdsa.PrivateKey, applyTxOpts TxOptsFn) *types.Receipt {
	return SendL2TxWithID(t, cfg.L2ChainIDBig(), l2Client, privKey, applyTxOpts)
}

// CheckSyncedL2Block verifies both receipt roots against the sequenced payload
// and compares Mantle RPC fields that are not committed to the receipt trie.
func CheckSyncedL2Block(t *testing.T, seq *sources.EthClient, verifier *ethclient.Client, tx *types.Receipt) eth.BlockID {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	env, err := seq.PayloadByHash(ctx, tx.BlockHash)
	require.NoError(t, err)
	payload := env.ExecutionPayload
	want, err := sources.FetchL2BlockReceipts(ctx, seq.RPC(), payload)
	require.NoError(t, err)
	got, err := sources.FetchL2BlockReceipts(ctx, verifier.Client(), payload)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Greater(t, len(got), int(tx.TransactionIndex))
	require.Equal(t, tx.TxHash, got[tx.TransactionIndex].TxHash)
	require.NotNil(t, got[0].DepositNonce, "L1 info deposit nonce")
	require.NotNil(t, got[tx.TransactionIndex].TokenRatio, "user transaction token ratio")
	return payload.ID()
}

func SendL2SetCodeTx(cfg e2esys.SystemConfig, l2Client *ethclient.Client, privKey *ecdsa.PrivateKey, applyTxOpts TxOptsFn) (*types.Receipt, error) {
	opts := defaultTxOpts()
	applyTxOpts(opts)
	chainID := uint256.MustFromBig(cfg.L2ChainIDBig())

	setCodeAuthorization := types.SetCodeAuthorization{
		ChainID: *chainID,
		Address: common.HexToAddress("0xab"), // arbitrary nonzero address
		Nonce:   opts.Nonce,
	}

	signedAuth, err := types.SignSetCode(privKey, setCodeAuthorization)
	if err != nil {
		return nil, err
	}

	tx := types.MustSignNewTx(privKey, types.LatestSignerForChainID(cfg.L2ChainIDBig()), &types.SetCodeTx{
		ChainID:   chainID,
		Nonce:     opts.Nonce, // Already have deposit
		To:        *opts.ToAddr,
		Value:     uint256.MustFromBig(opts.Value),
		GasTipCap: uint256.MustFromBig(opts.GasTipCap),
		GasFeeCap: uint256.MustFromBig(opts.GasFeeCap),
		Gas:       opts.Gas,
		Data:      opts.Data,
		AuthList:  []types.SetCodeAuthorization{signedAuth},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err = l2Client.SendTransaction(ctx, tx)
	if err != nil {
		return nil, err
	}

	receipt, err := wait.ForReceiptOK(ctx, l2Client, tx.Hash())
	if err != nil {
		return nil, err
	}
	return receipt, nil
}

type TxOptsFn func(opts *TxOpts)

type TxOpts struct {
	ToAddr         *common.Address
	Nonce          uint64
	Value          *big.Int
	Gas            uint64
	GasTipCap      *big.Int
	GasFeeCap      *big.Int
	Data           []byte
	ExpectedStatus uint64
	VerifyClients  []*ethclient.Client
}

// VerifyOnClients adds additional l2 clients that should sync the block the tx is included in
// Checks that the receipt received from these clients is equal to the receipt received from the sequencer
func (o *TxOpts) VerifyOnClients(clients ...*ethclient.Client) {
	o.VerifyClients = append(o.VerifyClients, clients...)
}

func defaultTxOpts() *TxOpts {
	return &TxOpts{
		ToAddr:         nil,
		Nonce:          0,
		Value:          common.Big0,
		GasTipCap:      big.NewInt(10),
		GasFeeCap:      big.NewInt(200),
		Gas:            21_000,
		Data:           nil,
		ExpectedStatus: types.ReceiptStatusSuccessful,
	}
}
