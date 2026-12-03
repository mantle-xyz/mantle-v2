package derive

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

// These are the same fixed type-0x7e transactions Kona derives for the Arsia boundary.
func TestMantleL1InfoDepositVectors(t *testing.T) {
	data, err := os.ReadFile("../../../rust/kona/crates/protocol/protocol/testdata/mantle_l1_info_vectors.json")
	require.NoError(t, err)
	var fixture struct {
		RollupConfig rollup.Config
		L1Header     types.Header
		SystemConfig eth.SystemConfig
		Cases        []struct {
			Name           string
			L2Time         uint64
			SequenceNumber uint64
			SourceHash     common.Hash
			TxHash         common.Hash
			Transaction    hexutil.Bytes
		}
	}
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NoError(t, fixture.RollupConfig.AlignOpWithMantle())
	require.Len(t, fixture.Cases, 3)
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			raw, err := L1InfoDepositBytes(&fixture.RollupConfig, params.SepoliaChainConfig, fixture.SystemConfig,
				tc.SequenceNumber, eth.HeaderBlockInfo(&fixture.L1Header), tc.L2Time)
			require.NoError(t, err)
			var tx types.Transaction
			require.NoError(t, tx.UnmarshalBinary(raw))
			require.Equal(t, tc.SourceHash, tx.SourceHash())
			require.Equal(t, tc.TxHash, tx.Hash())
			require.Equal(t, []byte(tc.Transaction), raw)
		})
	}
}
