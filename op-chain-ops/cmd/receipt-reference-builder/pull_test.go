package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUserDeposits(t *testing.T) {
	var block depositBlock
	require.NoError(t, json.Unmarshal([]byte(`{"number":"0x2a","transactions":[
		{"type":"0x7e","from":"0xDeaDDEaDDeAdDeAdDEAdDEaddeAddEAdDEAd0001"},
		{"type":"0x7e","from":"0x0000000000000000000000000000000000000002","nonce":"0x0"},
		{"type":"0x7e","from":"0x0000000000000000000000000000000000000003","nonce":"0x2a"},
		{"type":"0x2","nonce":"0x4"}
	]}`), &block))
	got, err := block.userDeposits(42)
	require.NoError(t, err)
	require.Equal(t, result{BlockNumber: 42, Nonces: []uint64{0, 42}}, got)
	_, err = block.userDeposits(41)
	require.ErrorContains(t, err, "invalid block")
	block.Transactions[1].Nonce = nil
	_, err = block.userDeposits(42)
	require.ErrorContains(t, err, "missing deposit nonce")
	block.Transactions[1].From = nil
	_, err = block.userDeposits(42)
	require.ErrorContains(t, err, "missing deposit sender")
	block.Transactions[1] = nil
	_, err = block.userDeposits(42)
	require.ErrorContains(t, err, "invalid transaction")
}
