package derive

import (
	"bytes"
	crand "crypto/rand"
	"encoding/binary"
	"fmt"
	"math/big"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"

	"github.com/ethereum-optimism/optimism/op-core/forks"
	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testutils"
)

var (
	MockDepositContractAddr               = common.HexToAddress("0xdeadbeefdeadbeefdeadbeefdeadbeef00000000")
	_                       eth.BlockInfo = (*testutils.MockBlockInfo)(nil)
)

type infoTest struct {
	name    string
	mkInfo  func(rng *rand.Rand) *testutils.MockBlockInfo
	mkL1Cfg func(rng *rand.Rand, l1Info eth.BlockInfo) eth.SystemConfig
	seqNr   func(rng *rand.Rand) uint64
}

func randomL1Cfg(rng *rand.Rand, l1Info eth.BlockInfo) eth.SystemConfig {
	return eth.SystemConfig{
		BatcherAddr: testutils.RandomAddress(rng),
		Overhead:    [32]byte{},
		Scalar:      [32]byte{},
		GasLimit:    1234567,
	}
}

func extractDAFootprintGasScalar(data []byte) (uint16, error) {
	if len(data) < L1InfoJovianLen {
		return 0, fmt.Errorf("L1 attributes transaction data too short for DA footprint gas scalar: %d", len(data))
	}
	// Future forks need to be added here
	if !bytes.Equal(data[0:4], L1InfoFuncJovianBytes4) {
		return 0, fmt.Errorf("L1 attributes transaction data does not have Jovian selector")
	}
	daFootprintGasScalar := binary.BigEndian.Uint16(data[L1InfoJovianLen-2 : L1InfoJovianLen])
	return daFootprintGasScalar, nil
}

func TestParseL1InfoDepositTxData(t *testing.T) {
	randomSeqNr := func(rng *rand.Rand) uint64 {
		return rng.Uint64()
	}
	// Go 1.18 will have native fuzzing for us to use, until then, we cover just the below cases
	cases := []infoTest{
		{"random", testutils.MakeBlockInfo(nil), randomL1Cfg, randomSeqNr},
		{"zero basefee", testutils.MakeBlockInfo(func(l *testutils.MockBlockInfo) {
			l.InfoBaseFee = new(big.Int)
		}), randomL1Cfg, randomSeqNr},
		{"zero time", testutils.MakeBlockInfo(func(l *testutils.MockBlockInfo) {
			l.InfoTime = 0
		}), randomL1Cfg, randomSeqNr},
		{"zero num", testutils.MakeBlockInfo(func(l *testutils.MockBlockInfo) {
			l.InfoNum = 0
		}), randomL1Cfg, randomSeqNr},
		{"zero seq", testutils.MakeBlockInfo(nil), randomL1Cfg, func(rng *rand.Rand) uint64 {
			return 0
		}},
		{"all zero", func(rng *rand.Rand) *testutils.MockBlockInfo {
			return &testutils.MockBlockInfo{InfoBaseFee: new(big.Int)}
		}, randomL1Cfg, func(rng *rand.Rand) uint64 {
			return 0
		}},
	}
	var rollupCfg rollup.Config
	for i, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rng := rand.New(rand.NewSource(int64(1234 + i)))
			info := testCase.mkInfo(rng)
			l1Cfg := testCase.mkL1Cfg(rng, info)
			seqNr := testCase.seqNr(rng)
			depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, l1Cfg, seqNr, info, 0)
			require.NoError(t, err)
			res, err := L1BlockInfoFromBytes(&rollupCfg, info.Time(), depTx.Data)
			require.NoError(t, err, "expected valid deposit info")
			assert.Equal(t, res.Number, info.NumberU64())
			assert.Equal(t, res.Time, info.Time())
			assert.True(t, res.BaseFee.Sign() >= 0)
			assert.Equal(t, res.BaseFee.Bytes(), info.BaseFee().Bytes())
			assert.Equal(t, res.BlockHash, info.Hash())
			assert.Equal(t, res.SequenceNumber, seqNr)
			assert.Equal(t, res.BatcherAddr, l1Cfg.BatcherAddr)
			assert.Equal(t, res.L1FeeOverhead, l1Cfg.Overhead)
			assert.Equal(t, res.L1FeeScalar, l1Cfg.Scalar)
		})
	}
	t.Run("no data", func(t *testing.T) {
		_, err := L1BlockInfoFromBytes(&rollupCfg, 0, nil)
		assert.Error(t, err)
	})
	t.Run("not enough data", func(t *testing.T) {
		_, err := L1BlockInfoFromBytes(&rollupCfg, 0, []byte{1, 2, 3, 4})
		assert.Error(t, err)
	})
	t.Run("too much data", func(t *testing.T) {
		_, err := L1BlockInfoFromBytes(&rollupCfg, 0, make([]byte, 4+32+32+32+32+32+1))
		assert.Error(t, err)
	})
	t.Run("invalid selector", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, 0)
		require.NoError(t, err)
		_, err = crand.Read(depTx.Data[0:4])
		require.NoError(t, err)
		_, err = L1BlockInfoFromBytes(&rollupCfg, info.Time(), depTx.Data)
		require.ErrorContains(t, err, "function signature")
	})
	t.Run("regolith", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{}
		rollupCfg.ActivateAtGenesis(forks.Regolith)
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, 0)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
	})
	t.Run("ecotone", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Ecotone)
		// run 1 block after ecotone transition
		timestamp := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, timestamp)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoEcotoneLen, len(depTx.Data))
		require.Equal(t, L1InfoFuncEcotoneBytes4, depTx.Data[:4])
	})
	t.Run("activation-block ecotone", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Delta)
		ecotoneTime := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime // activate ecotone just after genesis
		rollupCfg.EcotoneTime = &ecotoneTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, ecotoneTime)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoBedrockLen, len(depTx.Data))
		require.Equal(t, L1InfoFuncBedrockBytes4, depTx.Data[:4])
	})
	t.Run("genesis-block ecotone", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Ecotone)
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, rollupCfg.Genesis.L2Time)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoEcotoneLen, len(depTx.Data))
		require.Equal(t, L1InfoFuncEcotoneBytes4, depTx.Data[:4])
	})
	t.Run("isthmus", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Isthmus)
		// run 1 block after isthmus transition
		timestamp := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, timestamp)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoIsthmusLen, len(depTx.Data))
	})
	t.Run("activation-block isthmus", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Holocene)
		isthmusTime := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime // activate isthmus just after genesis
		rollupCfg.IsthmusTime = &isthmusTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, isthmusTime)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		// Isthmus activation block still uses previous format
		// In Mantle, Granite also maps to MantleArsia, so it uses Isthmus format with Arsia signature
		require.Equal(t, L1InfoEcotoneLen, len(depTx.Data))
		require.Equal(t, L1InfoFuncEcotoneBytes4, depTx.Data[:4])
	})
	t.Run("genesis-block isthmus", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Isthmus)
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, rollupCfg.Genesis.L2Time)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoIsthmusLen, len(depTx.Data))
	})
	t.Run("jovian", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Jovian)
		// run 1 block after Jovian transition
		timestamp := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, timestamp)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoJovianLen, len(depTx.Data))
		dafgs, err := extractDAFootprintGasScalar(depTx.Data)
		require.NoError(t, err)
		// randomL1Cfg has scalar 0, which should be translated to the default value.
		require.Equal(t, uint16(DAFootprintGasScalarDefault), dafgs)
	})
	t.Run("activation-block jovian", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Isthmus)
		jovianTime := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime // activate jovian just after genesis
		rollupCfg.InteropTime = &jovianTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, jovianTime)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		// Jovian activates, but Isthmus L1 info is still used at this upgrade block
		require.Equal(t, L1InfoIsthmusLen, len(depTx.Data))
		require.Equal(t, L1InfoFuncIsthmusBytes4, depTx.Data[:4])
	})
	t.Run("genesis-block jovian", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Jovian)
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, rollupCfg.Genesis.L2Time)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoJovianLen, len(depTx.Data))
	})
	t.Run("interop", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Interop)
		// run 1 block after interop transition
		timestamp := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, timestamp)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoJovianLen, len(depTx.Data), "the length is same in interop")
	})
	t.Run("activation-block interop", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Jovian)
		interopTime := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime // activate interop just after genesis
		rollupCfg.InteropTime = &interopTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, interopTime)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoJovianLen, len(depTx.Data))
		require.Equal(t, L1InfoFuncJovianBytes4, depTx.Data[:4])
	})
	t.Run("genesis-block interop", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}}
		rollupCfg.ActivateAtGenesis(forks.Interop)
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, rollupCfg.Genesis.L2Time)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		require.Equal(t, L1InfoJovianLen, len(depTx.Data))
	})
	t.Run("arsia uses jovian format with arsia signature", func(t *testing.T) {
		rng := rand.New(rand.NewSource(1234))
		info := testutils.MakeBlockInfo(nil)(rng)
		// L1ChainID required: the Arsia path calls ChainIDFromBig(L1ChainID), which panics on nil.
		rollupCfg := rollup.Config{BlockTime: 2, Genesis: rollup.Genesis{L2Time: 1000}, L1ChainID: big.NewInt(1)}
		rollupCfg.ActivateAtGenesis(forks.Jovian)
		rollupCfg.MantleActivateAtGenesis(forks.MantleArsia)
		// Arsia timestamp - one block after genesis to avoid activation block
		timestamp := rollupCfg.Genesis.L2Time + rollupCfg.BlockTime
		depTx, err := L1InfoDeposit(&rollupCfg, params.MergedTestChainConfig, randomL1Cfg(rng, info), randomSeqNr(rng), info, timestamp)
		require.NoError(t, err)
		require.False(t, depTx.IsSystemTransaction)
		require.Equal(t, depTx.Gas, uint64(RegolithSystemTxGas))
		// Arsia (via Jovian) uses same data length as Jovian
		require.Equal(t, L1InfoJovianLen, len(depTx.Data))
		// Mantle's Arsia fork includes Isthmus features but uses Arsia function signature
		// Since Isthmus maps to MantleArsia, the signature should be Arsia
		require.Equal(t, L1InfoFuncArsiaBytes4, depTx.Data[:4], "Jovian activation should use Arsia signature for Mantle")

		// Verify it can be decoded back
		res, err := L1BlockInfoFromBytes(&rollupCfg, timestamp, depTx.Data)
		require.NoError(t, err, "should decode Arsia format")
		assert.Equal(t, res.Number, info.NumberU64())
		assert.Equal(t, res.Time, info.Time())
	})
}

func TestL1InfoBlobFeeAcrossElysium(t *testing.T) {
	l1 := params.MainnetChainConfig
	excess := uint64(20_000_000)
	h := &types.Header{Number: big.NewInt(1), Time: *l1.BPO2Time, BaseFee: big.NewInt(1), ExcessBlobGas: &excess}
	cfg := &rollup.Config{BlockTime: 2, L1ChainID: l1.ChainID}
	elysium := h.Time + 4
	cfg.MantleActivateAt(forks.MantleElysium, elysium)
	require.NoError(t, cfg.AlignOpWithMantle())

	// Use a real header to exercise the frozen Prague and active BPO2 fractions.
	for _, tc := range []struct {
		time uint64
		want int64
	}{
		{elysium - 2, 54},
		{elysium, 54},
		{elysium + 2, 5},
	} {
		tx, err := L1InfoDeposit(cfg, l1, eth.SystemConfig{}, 0, eth.HeaderBlockInfo(h), tc.time)
		require.NoError(t, err)
		info, err := L1BlockInfoFromBytes(cfg, tc.time, tx.Data)
		require.NoError(t, err)
		require.Equal(t, big.NewInt(tc.want), info.BlobBaseFee)
	}

	data, err := L1InfoDepositBytes(cfg, &params.ChainConfig{}, eth.SystemConfig{}, 0, eth.HeaderBlockInfo(h), elysium+2)
	require.ErrorContains(t, err, "no active blob schedule")
	require.Nil(t, data)
}

func TestPectraOverrideChecksBothBlobSchedules(t *testing.T) {
	l1 := params.SepoliaChainConfig
	fix := *l1.PragueTime + 12
	cfg := &rollup.Config{BlockTime: 2, L1ChainID: l1.ChainID, PectraBlobScheduleTime: &fix}
	cfg.MantleActivateAt(forks.MantleArsia, 0)
	require.NoError(t, cfg.AlignOpWithMantle())
	excess := uint64(40_000_000)
	h := &types.Header{Number: big.NewInt(1), Time: fix - 1, BaseFee: big.NewInt(1), ExcessBlobGas: &excess}
	deposit := func(chain *params.ChainConfig) (*optypes.DepositTx, error) {
		return L1InfoDeposit(cfg, chain, eth.SystemConfig{}, 0, eth.HeaderBlockInfo(h), fix+2)
	}
	_, err := deposit(&params.ChainConfig{})
	require.ErrorContains(t, err, "no active blob schedule")

	// The L2 timestamp is already past the fix. Only the L1 timestamp matters.
	for _, tc := range []struct {
		time uint64
		want int64
	}{{fix - 1, 159773}, {fix, 2944}} {
		h.Time = tc.time
		tx, err := deposit(l1)
		require.NoError(t, err)
		info, err := L1BlockInfoFromBytes(cfg, fix+2, tx.Data)
		require.NoError(t, err)
		require.Equal(t, big.NewInt(tc.want), info.BlobBaseFee)
	}

	// This value fits Prague's fee but exceeds the Cancun limit.
	h.Time = fix - 1
	excess = 178 * params.DefaultCancunBlobConfig.UpdateFraction
	_, err = deposit(l1)
	require.ErrorContains(t, err, "calculate Cancun blob base fee")
}

func TestPayloadL1Info(t *testing.T) {
	cfg := &rollup.Config{}
	origin := &testutils.MockBlockInfo{InfoHash: common.Hash{0xab}, InfoNum: 19, InfoBaseFee: big.NewInt(7)}
	sys := eth.SystemConfig{BatcherAddr: common.Address{0xcd}, GasLimit: 30_000_000}
	raw, err := L1InfoDepositBytes(cfg, params.MergedTestChainConfig, sys, 3, origin, 4)
	require.NoError(t, err)

	payload := &eth.ExecutionPayload{
		BlockNumber: 2, Timestamp: 4, GasLimit: eth.Uint64Quantity(sys.GasLimit),
		Transactions: []eth.Data{raw},
	}
	ref, err := PayloadToBlockRef(cfg, payload)
	require.NoError(t, err)
	require.Equal(t, eth.BlockID{Hash: origin.Hash(), Number: origin.NumberU64()}, ref.L1Origin)
	require.Equal(t, uint64(3), ref.SequenceNumber)
	got, err := PayloadToSystemConfig(cfg, payload)
	require.NoError(t, err)
	require.Equal(t, sys.BatcherAddr, got.BatcherAddr)
	require.Equal(t, sys.GasLimit, got.GasLimit)

	emptyDeposit, err := (&optypes.DepositTx{}).MarshalBinary()
	require.NoError(t, err)
	for name, txs := range map[string][]eth.Data{
		"missing":         nil,
		"empty":           {{}},
		"wrong type":      {append(eth.Data{2}, raw[1:]...)},
		"truncated":       {raw[:len(raw)-1]},
		"missing L1 info": {emptyDeposit},
	} {
		t.Run(name, func(t *testing.T) {
			payload.Transactions = txs
			_, err := PayloadToBlockRef(cfg, payload)
			require.Error(t, err)
			_, err = PayloadToSystemConfig(cfg, payload)
			require.Error(t, err)
		})
	}
}
