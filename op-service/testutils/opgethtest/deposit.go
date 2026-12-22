// Package opgethtest isolates helpers for tests that still need in-process
// op-geth blocks. Shared RPC test utilities must also build with upstream geth.
package opgethtest

import (
	"github.com/ethereum/go-ethereum/core/types"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
)

// Deposit adapts a Mantle deposit for tests that still build in-process
// op-geth blocks. Remove this adapter when those tests move to raw payloads.
func Deposit(dep *optypes.DepositTx) *types.Transaction {
	return types.NewTx((*types.DepositTx)(dep))
}
