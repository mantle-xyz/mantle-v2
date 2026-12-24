package fees

import (
	"encoding/binary"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
)

func TestDAFootprintArsia(t *testing.T) {
	// The first two transactions of Mantle mainnet block 95483648, also used
	// by Mantle Reth's mantle_receipt_fields_from_block_and_tx test.
	info := hexutil.MustDecode("0x7ef90107a0ad9ed1416f03f55454c736fb50459359b5c059e9c7c5dbc5cfa36427f7c03dad94deaddeaddeaddeaddeaddeaddeaddeaddead00019442000000000000000000000000000000000000158080830f42408080b8b249e723830002943b000000000000000000000002000000006a0adfd700000000017f51ff0000000000000000000000000000000000000000000000000000000008b39d5a000000000000000000000000000000000000000000000000003cb55453060882b6c48a1019b05408945ea0657d8e2c880bfcd2ca190cb2033967e066408d9dea0000000000000000000000002f40d796917ffb642bd2e2bdd2c762a5e40fd74905f5e10000000000000000000190")
	user := hexutil.MustDecode("0xf901198312e326850ba6f3c417832625a09488a8984f2b8507bbc1c699594e3a4ecdefed47848a02b111097614c86f1effb8a457b8249256d865729f3f4bfab79878291e948ee50aa31f4f2a85d7c0c631ce9c8d0ab20c56d865729f3f4bfab79878291e948ee50aa31f4f2a85d571d738b88845e5ac4b56d865729f3f4bfab79878291e948ee50aa31f4f2a85d7c0606f303613e4b6a356d865729f3f4bfab79878291e948ee50aa31f4f2a85d7c0aeda68a1f16059ee56d865729f3f4bfab79878291e948ee50aa31f4f2a85d5195776fa0c0c6a05aa822733a0c62f8997cc96dad21d707eb6c44987e9b12ee486a579bd95168cd3002696f583a02ffc25180f1a6f078506afea340d259a9d28f1e08f1e594d0cb902e355779503")
	// Mantle op-geth v1.6.4 reports 137 estimated bytes and a scalar of 400.
	got, err := CalcDAFootprint([]hexutil.Bytes{info, user})
	require.NoError(t, err)
	require.Equal(t, uint64(54800), got)
	deposit, err := (&optypes.DepositTx{}).MarshalBinary()
	require.NoError(t, err)
	got, err = CalcDAFootprint([]hexutil.Bytes{info, deposit, user, user})
	require.NoError(t, err)
	require.Equal(t, uint64(109600), got)
}

func TestDAFootprintBoundaries(t *testing.T) {
	attributes := func(size int, selector uint32) hexutil.Bytes {
		data := make([]byte, size)
		binary.BigEndian.PutUint32(data, selector)
		raw, err := (&optypes.DepositTx{Data: data}).MarshalBinary()
		require.NoError(t, err)
		return raw
	}
	activation := attributes(260, 0x015d8eb9)
	arsia := attributes(178, 0x49e72383)
	for _, info := range []hexutil.Bytes{activation, arsia} {
		got, err := CalcDAFootprint([]hexutil.Bytes{info, info})
		require.NoError(t, err)
		require.Zero(t, got)
	}
	for name, txs := range map[string][]hexutil.Bytes{
		"missing deposit":         nil,
		"user first":              {{0x02}},
		"bad encoding":            {{optypes.DepositTxType}},
		"empty transaction":       {arsia, nil},
		"user at activation":      {activation, {0x02}, activation},
		"bad activation selector": {attributes(260, 0)},
		"long calldata":           {attributes(179, 0x49e72383)},
		"short calldata":          {attributes(177, 0x49e72383)},
		"OP Jovian selector":      {attributes(178, 0x3db6be2b)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := CalcDAFootprint(txs)
			require.Error(t, err)
		})
	}
}
