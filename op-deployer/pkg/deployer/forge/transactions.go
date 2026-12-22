package forge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
)

// Transaction is an unsigned transaction that forge recorded for a script. It has no fees or gas
// limit: txmgr sets them.
type Transaction struct {
	From       common.Address   `json:"from"`
	To         *common.Address  `json:"to"`
	Nonce      hexutil.Uint64   `json:"nonce"`
	Value      *hexutil.U256    `json:"value"`
	Input      hexutil.Bytes    `json:"input"`
	ChainID    *hexutil.Big     `json:"chainId"`
	Type       hexutil.Uint64   `json:"type"`
	AccessList types.AccessList `json:"accessList"`
}

// readTransactions reads the sole dry-run file of a run's private broadcast directory.
func readTransactions(dir string, chainID uint64, count uint64) ([]Transaction, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*", "dry-run", "*-latest.json"))
	if err != nil {
		return nil, fmt.Errorf("failed to locate forge transactions: %w", err)
	}
	// Forge 1.8.3 does not write a manifest for an idempotent script.
	// Check the simulated sender nonce before accepting an empty result.
	if len(paths) == 0 && count == 0 {
		return nil, nil
	}
	if len(paths) != 1 {
		return nil, fmt.Errorf("expected one forge dry-run transaction file, got %d", len(paths))
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		return nil, fmt.Errorf("failed to read forge transactions: %w", err)
	}
	var manifest struct {
		Chain        *uint64 `json:"chain"`
		Transactions *[]struct {
			Type        string          `json:"transactionType"`
			Transaction json.RawMessage `json:"transaction"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("invalid forge transaction file: %w", err)
	}
	if manifest.Transactions == nil {
		return nil, errors.New("forge transaction file has no transaction list")
	}
	if manifest.Chain == nil || *manifest.Chain != chainID {
		return nil, fmt.Errorf("forge manifest does not match chain %d", chainID)
	}
	if uint64(len(*manifest.Transactions)) != count {
		return nil, fmt.Errorf("forge recorded %d transactions, expected %d", len(*manifest.Transactions), count)
	}
	out := make([]Transaction, 0, len(*manifest.Transactions))
	for i, record := range *manifest.Transactions {
		tx, err := decodeTransaction(record.Transaction)
		if err != nil {
			return nil, fmt.Errorf("invalid forge transaction %d: %w", i, err)
		}
		switch record.Type {
		case "CREATE":
			if tx.To != nil {
				return nil, fmt.Errorf("forge CREATE transaction %d has a target", i)
			}
		case "CALL", "CREATE2":
			if tx.To == nil {
				return nil, fmt.Errorf("forge %s transaction %d has no target", record.Type, i)
			}
		default:
			return nil, fmt.Errorf("unsupported forge transaction kind %q", record.Type)
		}
		out = append(out, tx)
	}
	return out, nil
}

func decodeTransaction(data []byte) (Transaction, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return Transaction{}, err
	}
	for _, name := range []string{"from", "to", "nonce", "value", "input", "chainId"} {
		value, ok := fields[name]
		if !ok || (name != "to" && bytes.Equal(bytes.TrimSpace(value), []byte("null"))) {
			return Transaction{}, fmt.Errorf("missing %s", name)
		}
	}
	// Fail closed rather than silently dropping authorizations, blob data, or future fields
	// that could change what txmgr signs. Only ordinary transaction fields are supported.
	for name := range fields {
		switch name {
		case "from", "to", "nonce", "value", "input", "chainId", "type", "accessList",
			"gas", "gasPrice", "maxFeePerGas", "maxPriorityFeePerGas":
		default:
			return Transaction{}, fmt.Errorf("unsupported transaction field %q", name)
		}
	}
	var tx Transaction
	if err := json.Unmarshal(data, &tx); err != nil {
		return Transaction{}, err
	}
	return tx, nil
}
