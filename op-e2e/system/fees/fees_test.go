package fees

import (
	"math/big"
	"testing"

	op_e2e "github.com/ethereum-optimism/optimism/op-e2e"

	opfees "github.com/ethereum-optimism/optimism/op-core/fees"
	"github.com/ethereum-optimism/optimism/op-core/forks"
	"github.com/ethereum-optimism/optimism/op-core/predeploys"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/geth"
	"github.com/ethereum-optimism/optimism/op-e2e/mantlebindings"
	"github.com/ethereum-optimism/optimism/op-e2e/system/e2esys"
	"github.com/ethereum-optimism/optimism/op-e2e/system/helpers"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	op_e2e.RunMain(m)
}

// Mantle has two allocation modes. Arsia activates the OP forks through Jovian together.
func TestFees(t *testing.T) {
	for _, tc := range []struct {
		name     string
		arsia    bool
		operator bool
	}{
		{"limb", false, false},
		{"arsia", true, false},
		{"arsia_with_operator_fee", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op_e2e.InitParallel(t)
			cfg := e2esys.DefaultSystemConfig(t)
			dc := cfg.DeployConfig
			dc.ActivateMantleForkAtGenesis(forks.MantleLimb)
			// Limb scales execution gas by the token ratio (3000 in the test alloc).
			if !tc.arsia {
				dc.L2GenesisBlockGasLimit = 200_000_000
			}
			if tc.arsia {
				dc.ActivateMantleForkAtGenesis(forks.MantleArsia)
			}
			dc.L1GenesisBlockBaseFeePerGas = (*hexutil.Big)(big.NewInt(7))
			dc.GasPriceOracleOperatorFeeScalar = 0
			dc.GasPriceOracleOperatorFeeConstant = 0
			if tc.operator {
				dc.GasPriceOracleOperatorFeeScalar = 345_000_000
				dc.GasPriceOracleOperatorFeeConstant = 1_230_000
			}
			testFees(t, cfg, tc.arsia)
		})
	}
}

func testFees(t *testing.T, cfg e2esys.SystemConfig, arsia bool) {
	sys, err := cfg.Start(t)
	require.NoError(t, err)
	seq := sys.NodeClient("sequencer")
	verifier := sys.NodeClient("verifier")
	source := sys.NodeSourceClient("sequencer")
	ctx := t.Context()
	_, err = geth.WaitForBlock(big.NewInt(1), verifier)
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(cfg.Secrets.Alice.PublicKey)
	amount := big.NewInt(params.Ether)
	tip := big.NewInt(params.GWei)
	sent := helpers.SendL2Tx(t, cfg, seq, cfg.Secrets.Alice, func(opts *helpers.TxOpts) {
		opts.ToAddr = &common.Address{0xff, 0xff}
		opts.Value = amount
		opts.GasTipCap = tip
		opts.GasFeeCap = big.NewInt(5 * params.GWei)
		opts.Gas = 100_000
		if !arsia {
			opts.Gas = 100_000_000
		}
		opts.VerifyOnClients(verifier)
	})
	receipt, err := sources.FetchL2Receipt(ctx, source.RPC(), sent.TxHash)
	require.NoError(t, err)
	verified, err := sources.FetchL2Receipt(ctx, verifier.Client(), sent.TxHash)
	require.NoError(t, err)
	require.Equal(t, receipt, verified)
	require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
	header, err := seq.HeaderByHash(ctx, receipt.BlockHash)
	require.NoError(t, err)
	require.Equal(t, arsia, sys.RollupConfig.IsMantleArsia(header.Time))
	_, deposit, err := source.InfoAndFirstDepositByHash(ctx, receipt.BlockHash)
	require.NoError(t, err)
	info, err := derive.L1BlockInfoFromBytes(sys.RollupConfig, header.Time, deposit.Data)
	require.NoError(t, err)
	_, txs, err := source.InfoAndUserTxsByHash(ctx, receipt.BlockHash)
	require.NoError(t, err)
	require.Len(t, txs, 1)
	require.Equal(t, sent.TxHash, txs[0].Hash())
	raw, err := txs[0].MarshalBinary()
	require.NoError(t, err)
	data := opfees.NewRollupCostData(raw)
	gpo, err := mantlebindings.NewGasPriceOracle(predeploys.GasPriceOracleAddr, seq)
	require.NoError(t, err)
	opts := &bind.CallOpts{Context: ctx, BlockNumber: header.Number}
	ratio, err := gpo.TokenRatio(opts)
	require.NoError(t, err)
	require.Positive(t, ratio.Sign())
	require.Equal(t, ratio, receipt.TokenRatio)
	gpoFee, err := gpo.GetL1Fee(opts, raw)
	require.NoError(t, err)
	require.Equal(t, info.BaseFee, receipt.L1GasPrice)
	prev := new(big.Int).Sub(header.Number, common.Big1)
	delta := func(addr common.Address) *big.Int {
		t.Helper()
		before, err := seq.BalanceAt(ctx, addr, prev)
		require.NoError(t, err)
		after, err := seq.BalanceAt(ctx, addr, header.Number)
		require.NoError(t, err)
		return new(big.Int).Sub(after, before)
	}
	gas := new(big.Int).SetUint64(receipt.GasUsed)
	baseFee := new(big.Int).Mul(gas, header.BaseFee)
	priorityFee := new(big.Int).Mul(gas, tip)
	require.Equal(t, predeploys.SequencerFeeVaultAddr, header.Coinbase)

	require.Equal(t, baseFee, delta(predeploys.BaseFeeVaultAddr))
	require.Equal(t, priorityFee, delta(predeploys.SequencerFeeVaultAddr))
	l1Vault := new(big.Int)
	operator := new(big.Int)
	if arsia {
		active, err := gpo.IsArsia(opts)
		require.NoError(t, err)
		require.True(t, active)
		cost := opfees.NewL1CostFuncFjord(info.BaseFee, info.BlobBaseFee, new(big.Int).SetUint64(uint64(info.BaseFeeScalar)), new(big.Int).SetUint64(uint64(info.BlobBaseFeeScalar)))
		fee, used := cost(data)
		require.Equal(t, used, receipt.L1GasUsed)
		l1Vault.Mul(fee, ratio)
		require.Equal(t, l1Vault, receipt.L1Fee)
		// The GPO pads unsigned inputs with 68 bytes for a signature and quotes in ETH.
		data.FastLzSize += 68
		padded, _ := cost(data)
		require.Equal(t, padded, gpoFee)
		scalar, constant := info.OperatorFeeScalar, info.OperatorFeeConstant
		require.Equal(t, cfg.DeployConfig.GasPriceOracleOperatorFeeScalar, scalar)
		require.Equal(t, cfg.DeployConfig.GasPriceOracleOperatorFeeConstant, constant)
		operator.Mul(gas, new(big.Int).SetUint64(uint64(scalar)*100))
		operator.Add(operator, new(big.Int).SetUint64(constant))
		quoted, err := gpo.GetOperatorFee(opts, gas)
		require.NoError(t, err)
		require.Zero(t, operator.Cmp(quoted))
		if scalar == 0 && constant == 0 {
			require.Nil(t, receipt.OperatorFeeScalar)
			require.Nil(t, receipt.OperatorFeeConstant)
		} else {
			require.NotNil(t, receipt.OperatorFeeScalar)
			require.NotNil(t, receipt.OperatorFeeConstant)
			require.Equal(t, uint64(scalar), *receipt.OperatorFeeScalar)
			require.Equal(t, constant, *receipt.OperatorFeeConstant)
		}
	} else {
		// Limb charges the data cost as gas instead of crediting the L1 fee vault separately.
		overhead := new(big.Int).SetBytes(info.L1FeeOverhead[:])
		scalar := new(big.Int).SetBytes(info.L1FeeScalar[:])
		calldata := data.Zeroes*params.TxDataZeroGas + data.Ones*params.TxDataNonZeroGasEIP2028
		require.Equal(t, opfees.L1CostBedrock(calldata, info.BaseFee, overhead, scalar, ratio), receipt.L1Fee)
		require.Equal(t, opfees.L1CostBedrock(calldata+68*16, info.BaseFee, overhead, scalar, common.Big1), gpoFee)
	}
	require.Zero(t, l1Vault.Cmp(delta(predeploys.L1FeeVaultAddr)))
	require.Zero(t, operator.Cmp(delta(predeploys.OperatorFeeVaultAddr)))
	total := new(big.Int).Add(amount, baseFee)
	total.Add(total, priorityFee).Add(total, l1Vault).Add(total, operator)
	require.Equal(t, total, new(big.Int).Neg(delta(from)))
}
