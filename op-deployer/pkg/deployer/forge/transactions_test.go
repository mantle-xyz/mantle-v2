package forge

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

const testTransaction = `{"from":"0x0000000000000000000000000000000000000046","to":"0x0000000000000000000000000000000000000054","nonce":"0x3","value":"0x7","input":"0x0102","chainId":"0x7a69"}`

func TestDecodeTransaction(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(tx map[string]any)
		err    string
	}{
		{name: "valid"},
		{name: "missing nonce", mutate: func(tx map[string]any) { delete(tx, "nonce") }, err: "missing nonce"},
		{name: "null value", mutate: func(tx map[string]any) { tx["value"] = nil }, err: "missing value"},
		{name: "missing target", mutate: func(tx map[string]any) { delete(tx, "to") }, err: "missing to"},
		{name: "authorizations", mutate: func(tx map[string]any) { tx["authorizationList"] = []any{} }, err: "unsupported transaction field"},
		{name: "blobs", mutate: func(tx map[string]any) { tx["blobVersionedHashes"] = []any{} }, err: "unsupported transaction field"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var tx map[string]any
			require.NoError(t, json.Unmarshal([]byte(testTransaction), &tx))
			if tt.mutate != nil {
				tt.mutate(tx)
			}
			encoded, err := json.Marshal(tx)
			require.NoError(t, err)
			out, err := decodeTransaction(encoded)
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, common.Address{19: 'F'}, out.From)
			require.Equal(t, common.Address{19: 'T'}, *out.To)
			require.EqualValues(t, 3, out.Nonce)
			require.Equal(t, []byte{1, 2}, []byte(out.Input))
			require.Equal(t, "0x7a69", out.ChainID.String())
		})
	}
}

// TestDecodeTransactionOfflineCreate checks the contract creation of a run without an RPC, which
// forge records without a chain ID.
func TestDecodeTransactionOfflineCreate(t *testing.T) {
	out, err := decodeTransaction([]byte(`{"from":"0x0000000000000000000000000000000000000046","to":null,"nonce":"0x1","value":"0x0","input":"0x60"}`))
	require.NoError(t, err)
	require.Nil(t, out.To)
	require.Nil(t, out.ChainID)
}

func TestScriptTransactions(t *testing.T) {
	const valid = `{"success":true,"returned":"0x","broadcastable_transactions":[` + testTransaction + `]}`
	result, err := parseResultLine([]byte(valid))
	require.NoError(t, err)
	run, err := result.scriptRun()
	require.NoError(t, err)
	require.Len(t, run.Transactions, 1)
	require.Equal(t, common.Address{19: 'T'}, *run.Transactions[0].To)
	for _, line := range []string{
		`{"success":false,"returned":"0x","broadcastable_transactions":[]}`,
		`{"success":true,"broadcastable_transactions":[]}`,
		`{"success":true,"returned":"0x"}`,
		`{"success":true,"returned":"0x","broadcastable_transactions":[` + testTransaction + `,{}]}`,
	} {
		result, err := parseResultLine([]byte(line))
		require.NoError(t, err)
		run, err := result.scriptRun()
		require.Error(t, err)
		require.Empty(t, run.Transactions)
	}
}
