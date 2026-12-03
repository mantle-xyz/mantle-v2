package reorg

import (
	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/dsl"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

// ReplaceL1Origin builds a competing L1 block on the parent of an L2 block's origin.
// The caller pauses automatic L1 production before selecting the origin.
func ReplaceL1Origin(t devtest.T, l1 *dsl.L1ELNode, seq *dsl.TestSequencer, origin eth.BlockID) eth.L1BlockRef {
	old := l1.BlockRefByNumber(origin.Number)
	t.Require().Equal(origin.Hash, old.Hash, "expected the old L1 origin to be canonical")
	seq.SequenceBlock(t, l1.ChainID(), old.ParentHash)
	replacement := l1.BlockRefByNumber(origin.Number)
	t.Require().Equal(old.ParentHash, replacement.ParentHash, "replacement must be a sibling")
	t.Require().NotEqual(old.Hash, replacement.Hash, "L1 must change at height %d", origin.Number)
	return replacement
}
