package eip1559

import (
	"math"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"
)

type arsiaTime uint64

func (a arsiaTime) IsMantleArsia(t uint64) bool { return t >= uint64(a) }

func TestArsiaHeader(t *testing.T) {
	const fork = arsiaTime(20)
	minFee := uint64(12345)
	raw := hexutil.MustDecode("0x0100000008000000020000000000003039")
	require.Nil(t, EncodeOptimismExtraData(fork, 19, 8, 2, &minFee))
	require.NoError(t, ValidateOptimismExtraData(fork, 19, nil))
	require.Error(t, ValidateOptimismExtraData(fork, 19, raw))
	require.Error(t, ValidateOptimismExtraData(fork, 20, nil))
	d, e, m := DecodeOptimismExtraData(fork, 19, raw)
	require.Zero(t, d)
	require.Zero(t, e)
	require.Nil(t, m)
	for _, ts := range []uint64{20, 21} {
		require.NoError(t, ValidateOptimismExtraData(fork, ts, raw))
		require.Equal(t, raw, EncodeOptimismExtraData(fork, ts, 8, 2, &minFee))
		d, e, m := DecodeOptimismExtraData(fork, ts, raw)
		require.Equal(t, uint64(8), d)
		require.Equal(t, uint64(2), e)
		require.Equal(t, minFee, *m)
	}
	require.Panics(t, func() { EncodeOptimismExtraData(fork, 20, 8, 2, nil) })
	legacy := EncodeHoloceneExtraData(8, 2)
	require.NoError(t, ValidateHoloceneExtraData(legacy))
	require.Error(t, ValidateOptimismExtraData(fork, 19, legacy))
	require.Error(t, ValidateOptimismExtraData(fork, 20, legacy))
	_, _, m = DecodeMinBaseFeeExtraData(legacy)
	require.Nil(t, m)
}

func TestParameterBounds(t *testing.T) {
	for _, v := range []uint64{0, math.MaxUint64} {
		raw := EncodeMinBaseFeeExtraData(math.MaxUint32, 0, v)
		require.NoError(t, ValidateMinBaseFeeExtraData(raw))
		_, _, m := DecodeMinBaseFeeExtraData(raw)
		require.Equal(t, v, *m)
		raw[0] = 0
		require.Error(t, ValidateMinBaseFeeExtraData(raw))
	}
	require.NoError(t, ValidateHolocene1559Params(make([]byte, 8)))
	require.Error(t, ValidateHolocene1559Params(EncodeHolocene1559Params(0, 1)))
	require.Error(t, ValidateMinBaseFeeExtraData(EncodeMinBaseFeeExtraData(0, 1, 0)))
	require.Error(t, ValidateHolocene1559Params(make([]byte, 7)))
	require.Panics(t, func() { EncodeHolocene1559Params(1<<32, 0) })
	require.Panics(t, func() { EncodeMinBaseFeeExtraData(1, 1<<32, 0) })
}
