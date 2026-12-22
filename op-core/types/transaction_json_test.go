package types

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func TestDepositRPC(t *testing.T) {
	tx := &DepositTx{
		SourceHash: common.Hash{1}, From: common.Address{2}, Mint: big.NewInt(1),
		Gas: 21000, Value: big.NewInt(3), Data: []byte{0xab}, EthValue: big.NewInt(4),
		IsSystemTransaction: true,
	}
	for _, amount := range []*big.Int{nil, big.NewInt(0), big.NewInt(5)} {
		tx.EthTxValue = amount
		wire, err := json.Marshal(tx)
		require.NoError(t, err)
		var fields map[string]any
		require.NoError(t, json.Unmarshal(wire, &fields))
		require.Equal(t, "0x4", fields["ethValue"])
		require.Equal(t, "0x7e", fields["type"])
		if amount == nil {
			require.NotContains(t, fields, "ethTxValue")
		} else {
			require.Equal(t, "0x"+amount.Text(16), fields["ethTxValue"])
		}
		fields["nonce"] = "0xff"
		wire, err = json.Marshal(fields)
		require.NoError(t, err)
		var got DepositTx
		require.NoError(t, json.Unmarshal(wire, &got))
		if amount == nil {
			require.Nil(t, got.EthTxValue)
		} else {
			require.NotNil(t, got.EthTxValue)
			require.Zero(t, amount.Cmp(got.EthTxValue))
		}
		encoded, err := got.MarshalBinary()
		require.NoError(t, err)
		want, err := tx.MarshalBinary()
		require.NoError(t, err)
		require.Equal(t, want, encoded)
		require.Equal(t, tx.Hash(), got.Hash())
	}
}

func TestRejectInvalidDepositRPC(t *testing.T) {
	wire, err := json.Marshal(&DepositTx{Value: big.NewInt(0)})
	require.NoError(t, err)
	for key, value := range map[string]any{
		"type": "0x02", "gas": nil, "from": nil, "sourceHash": nil, "input": nil, "value": nil,
		"gasPrice": "0x1", "maxFeePerGas": "0x0", "accessList": []any{}, "v": "0x1",
		"ethTxValue": "0x00", "ethValue": "-0x1",
	} {
		t.Run(key, func(t *testing.T) {
			var fields map[string]any
			require.NoError(t, json.Unmarshal(wire, &fields))
			fields[key] = value
			bad, err := json.Marshal(fields)
			require.NoError(t, err)
			var got DepositTx
			require.Error(t, json.Unmarshal(bad, &got))
		})
	}
}
