package params

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNetworkDefaults(t *testing.T) {
	// Expected schedules from mantle-xyz/op-geth v1.6.4, in EL JSON format.
	for _, tc := range []struct {
		id       int64
		expected string
	}{
		{5000, `{"chainId":5000,"baseFeeTime":0,"bvmETHMintUpgradeTime":0,
			"metaTxV2UpgradeTime":0,"metaTxV3UpgradeTime":1742367600,
			"proxyOwnerUpgradeTime":1742367600,"mantleEverestTime":1742367600,
			"mantleSkadiTime":1756278000,"mantleLimbTime":1768374000,"mantleArsiaTime":1776841200}`},
		{5003, `{"chainId":5003,"baseFeeTime":1704891600,"bvmETHMintUpgradeTime":1720594800,
			"metaTxV2UpgradeTime":1720594800,"metaTxV3UpgradeTime":1720594800,
			"mantleEverestTime":1737010800,"mantleSkadiTime":1752649200,
			"mantleLimbTime":1764745200,"mantleArsiaTime":1774422000}`},
		{50002, `{"chainId":50002,"baseFeeTime":0,"bvmETHMintUpgradeTime":0,
			"metaTxV2UpgradeTime":0,"metaTxV3UpgradeTime":0,"mantleEverestTime":0,
			"mantleSkadiTime":0,"mantleLimbTime":0,"mantleArsiaTime":0,
			"mantleHoodiBvmUpgradeTime":1794380400}`},
	} {
		id := big.NewInt(tc.id)
		cfg := GetUpgradeConfigForMantle(id)
		raw, err := json.Marshal(cfg)
		require.NoError(t, err)
		require.JSONEq(t, tc.expected, string(raw))
		*cfg.MantleLimbTime = 123
		cfg.ChainID.SetInt64(1)
		require.Equal(t, tc.id, id.Int64())
		require.NotEqual(t, uint64(123), *GetUpgradeConfigForMantle(id).MantleLimbTime)
	}
	// A custom chain may share its low 64 bits with a known network.
	custom := new(big.Int).Lsh(big.NewInt(1), 64)
	custom.Add(custom, big.NewInt(5000))
	for _, id := range []*big.Int{nil, big.NewInt(1337), big.NewInt(-1), custom} {
		require.Nil(t, GetUpgradeConfigForMantle(id))
	}
}

func TestChainConfigJSON(t *testing.T) {
	const raw = `{"chainId":1337,"bedrockBlock":0,"regolithTime":0,"canyonTime":3,
		"ecotoneTime":3,"fjordTime":3,"graniteTime":3,"holoceneTime":3,
		"isthmusTime":3,"jovianTime":3,"interopTime":4,
		"shanghaiTime":1,"cancunTime":1,"pragueTime":1,"osakaTime":2,
		"mantleSkadiTime":1,"mantleLimbTime":2,"mantleArsiaTime":3,"mantleElysiumTime":5,
		"optimism":{"eip1559Elasticity":2,"eip1559Denominator":8,"eip1559DenominatorCanyon":0}}`
	var cfg ChainConfig
	require.NoError(t, json.Unmarshal([]byte(raw), &cfg))
	require.Nil(t, cfg.AmsterdamTime)
	require.Equal(t, uint64(0), *cfg.Optimism.EIP1559DenominatorCanyon)
	encoded, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.JSONEq(t, raw, string(encoded))
}
