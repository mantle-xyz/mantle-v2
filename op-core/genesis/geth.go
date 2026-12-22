package genesis

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/params"
)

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

// ToOpGeth adapts a spec for the remaining in-process op-geth test nodes.
// Decode just the config and fail if the linked geth drops any fork fields.
func (g *Genesis) ToOpGeth() (*core.Genesis, error) {
	if g.Config == nil {
		return nil, fmt.Errorf("missing L2 genesis config")
	}
	raw, err := json.Marshal(g.Config)
	if err != nil {
		return nil, err
	}
	var cfg params.ChainConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("cannot load L2 genesis in op-geth: %w", err)
	}
	out := g.gethGenesis()
	out.Config = &cfg
	return out, nil
}
