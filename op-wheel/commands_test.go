package wheel

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

func TestEngineVersionsFromChainConfig(t *testing.T) {
	var cfg opparams.ChainConfig
	require.NoError(t, json.Unmarshal([]byte(`{
		"chainId":1337,"mantleSkadiTime":10,"mantleLimbTime":20,
		"mantleArsiaTime":30,"canyonTime":30,"ecotoneTime":30,"isthmusTime":30
	}`), &cfg))
	rollup := rollupFromChainConfig(&cfg)
	require.Equal(t, cfg.ChainID, rollup.L2ChainID)
	require.Equal(t, eth.FCUV3, rollup.ForkchoiceUpdatedVersion(nil))
	for _, tc := range []struct {
		ts               uint64
		fcu, submit, get eth.EngineAPIMethod
	}{
		{9, eth.FCUV1, eth.NewPayloadV2, eth.GetPayloadV2},
		{10, eth.FCUV3, eth.NewPayloadV4, eth.GetPayloadV4},
		{19, eth.FCUV3, eth.NewPayloadV4, eth.GetPayloadV4},
		{20, eth.FCUV3, eth.NewPayloadV4, eth.GetPayloadV5},
		{30, eth.FCUV3, eth.NewPayloadV4, eth.GetPayloadV5},
	} {
		attr := &eth.PayloadAttributes{Timestamp: hexutil.Uint64(tc.ts)}
		require.Equal(t, tc.fcu, rollup.ForkchoiceUpdatedVersion(attr), "time %d", tc.ts)
		require.Equal(t, tc.submit, rollup.NewPayloadVersion(tc.ts), "time %d", tc.ts)
		require.Equal(t, tc.get, rollup.GetPayloadVersion(tc.ts), "time %d", tc.ts)
	}
}
