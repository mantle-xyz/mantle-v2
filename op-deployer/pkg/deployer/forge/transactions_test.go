package forge

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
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

func TestReadSimulation(t *testing.T) {
	const chainID = 31337
	const header = `{"chain":31337,"transactions":[`
	const call = header + `{"transactionType":"CALL","transaction":` + testTransaction + `}]}`
	create := strings.ReplaceAll(strings.Replace(call, "CALL", "CREATE", 1), `"0x0000000000000000000000000000000000000054"`, "null")
	result := func(first, end uint64) []byte {
		integer := abi.Type{T: abi.UintTy, Size: 64}
		outputs := abi.Arguments{{Type: integer}, {Type: integer}, {Type: abi.Type{T: abi.BytesTy}}}
		raw, err := outputs.Pack(first, end, []byte{0xfa})
		require.NoError(t, err)
		return []byte(fmt.Sprintf("{\"success\":true,\"returned\":%q}\nTransactions saved to broadcast/...", hexutil.Encode(raw)))
	}
	good := result(3, 4)
	for _, tt := range []struct {
		name      string
		stdout    []byte
		manifests []string
		err       string
	}{
		{"call", good, []string{call}, ""},
		{"create", good, []string{create}, ""},
		{"no broadcasts", result(3, 3), nil, ""},
		{"missing manifest", good, nil, "expected one"},
		{"multiple manifests", good, []string{call, call}, "expected one"},
		{"truncated", good, []string{header}, "invalid forge transaction file"},
		{"missing list", good, []string{`{"chain":31337}`}, "no transaction list"},
		{"partial list", result(3, 5), []string{call}, "recorded 1 transactions, expected 2"},
		{"unexpected list", result(3, 3), []string{call}, "recorded 1 transactions, expected 0"},
		{"wrong chain", good, []string{strings.Replace(call, "31337", "1", 1)}, "does not match chain"},
		{"bad create", good, []string{strings.Replace(call, "CALL", "CREATE", 1)}, "has a target"},
		{"bad call", good, []string{strings.Replace(create, "CREATE", "CALL", 1)}, "has no target"},
		{"unsupported", good, []string{strings.Replace(call, "CALL", "OTHER", 1)}, "unsupported forge transaction kind"},
		{"wrong start", result(2, 3), []string{call}, "invalid simulated nonce range"},
		{"end before start", result(3, 2), nil, "invalid simulated nonce range"},
		{"failed", []byte(`{"success":false,"returned":"0x"}`), nil, "did not report success"},
		{"bad return", []byte(`{"success":true,"returned":"0x00"}`), nil, "invalid BundleLive output"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for i, manifest := range tt.manifests {
				path := filepath.Join(dir, "BundleLive.s.sol", "31337", "dry-run")
				require.NoError(t, os.MkdirAll(path, 0700))
				require.NoError(t, os.WriteFile(filepath.Join(path, fmt.Sprintf("run-%d-latest.json", i)), []byte(manifest), 0600))
			}
			out, txs, err := readSimulation(tt.stdout, dir, chainID, 3)
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				require.Nil(t, txs)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []byte{0xfa}, out)
			require.Len(t, txs, len(tt.manifests))
		})
	}
}
