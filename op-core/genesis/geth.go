package genesis

import "github.com/ethereum/go-ethereum/core"

// gethGenesis projects the Ethereum fields for state and header hashing.
// The alloc is shared. Use ToBlock for the final Mantle header.
func (g *Genesis) gethGenesis() *core.Genesis {
	out := &core.Genesis{
		Nonce:         g.Nonce,
		Timestamp:     g.Timestamp,
		ExtraData:     g.ExtraData,
		GasLimit:      g.GasLimit,
		Difficulty:    g.Difficulty,
		Mixhash:       g.Mixhash,
		Coinbase:      g.Coinbase,
		Alloc:         g.Alloc,
		Number:        g.Number,
		GasUsed:       g.GasUsed,
		ParentHash:    g.ParentHash,
		BaseFee:       g.BaseFee,
		ExcessBlobGas: g.ExcessBlobGas,
		BlobGasUsed:   g.BlobGasUsed,
		SlotNumber:    g.SlotNumber,
	}
	if g.Config != nil {
		out.Config = g.Config.GethChainConfig()
	}
	return out
}
