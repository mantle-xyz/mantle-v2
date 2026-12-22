package fees

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common/hexutil"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
)

const (
	bedrockL1AttributesLen      = 260
	bedrockL1AttributesSelector = 0x015d8eb9
	arsiaL1AttributesLen        = 178
	// setL1BlockValuesArsia() shares the Jovian layout with a different selector.
	arsiaL1AttributesSelector = 0x49e72383
)

// CalcDAFootprint computes the BlobGasUsed expected for a Mantle block from
// Arsia onwards. The input is the canonical transaction list from a payload.
// Only the L1 attributes deposit needs decoding. All deposits are free.
func CalcDAFootprint(txs []hexutil.Bytes) (uint64, error) {
	if len(txs) == 0 || !optypes.IsDepositTxBytes(txs[0]) {
		return 0, errors.New("missing L1 attributes deposit")
	}
	info, err := optypes.UnmarshalDepositTx(txs[0])
	if err != nil {
		return 0, fmt.Errorf("invalid L1 attributes deposit: %w", err)
	}
	// The activation block still uses Bedrock attributes and only deposits.
	data := info.Data
	activation := len(data) == bedrockL1AttributesLen && binary.BigEndian.Uint32(data) == bedrockL1AttributesSelector
	var scalar uint64
	if !activation {
		if len(data) != arsiaL1AttributesLen || binary.BigEndian.Uint32(data) != arsiaL1AttributesSelector {
			return 0, errors.New("invalid Arsia L1 attributes")
		}
		scalar = uint64(binary.BigEndian.Uint16(data[arsiaL1AttributesLen-2 : arsiaL1AttributesLen]))
	}
	var total uint64
	for i, tx := range txs[1:] {
		if len(tx) == 0 {
			return 0, fmt.Errorf("empty transaction at index %d", i+1)
		}
		if optypes.IsDepositTxBytes(tx) {
			continue
		}
		if activation {
			return 0, errors.New("unexpected non-deposit transaction in Arsia activation block")
		}
		total += NewRollupCostData(tx).EstimatedDASize().Uint64() * scalar
	}
	return total, nil
}
