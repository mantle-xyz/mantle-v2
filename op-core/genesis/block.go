package genesis

import (
	"bytes"
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/ethereum/go-ethereum/trie"

	"github.com/ethereum-optimism/optimism/op-core/predeploys"
)

// ToBlock uses geth for the state root and header. Mantle op-geth
// v1.6.4 commits the message passer storage root starting at Skadi,
// including the interval before Arsia enables the OP Isthmus rules.
func (g *Genesis) ToBlock() *types.Block {
	block := g.gethGenesis().ToBlock()
	if g.Config == nil || g.Config.Optimism == nil || !g.Config.IsMantleSkadi(g.Timestamp) {
		return block
	}
	header := block.Header()
	root := storageRoot(g.Alloc, predeploys.L2ToL1MessagePasserAddr)
	header.WithdrawalsHash = &root
	return block.WithSeal(header)
}

// storageRoot returns the storage root of the account at addr in alloc. An account that
// alloc does not have has the empty root, like an account without storage.
func storageRoot(alloc types.GenesisAlloc, addr common.Address) common.Hash {
	account := alloc[addr]
	type leaf struct{ key, value []byte }
	leaves := make([]leaf, 0, len(account.Storage))
	for slot, value := range account.Storage {
		if value == (common.Hash{}) {
			continue // a zero value is the absence of the slot
		}
		enc, err := rlp.EncodeToBytes(common.TrimLeftZeroes(value[:]))
		if err != nil {
			panic(fmt.Errorf("encoding storage slot %s of %s: %w", slot, addr, err))
		}
		leaves = append(leaves, leaf{crypto.Keccak256(slot[:]), enc})
	}
	// A stack trie takes its keys in ascending order.
	slices.SortFunc(leaves, func(a, b leaf) int { return bytes.Compare(a.key, b.key) })
	st := trie.NewStackTrie(nil)
	for _, l := range leaves {
		if err := st.Update(l.key, l.value); err != nil {
			panic(fmt.Errorf("building genesis storage trie of %s: %w", addr, err))
		}
	}
	return st.Hash()
}
