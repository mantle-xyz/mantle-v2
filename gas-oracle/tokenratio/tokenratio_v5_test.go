package tokenratio

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetTokenPriceV5(t *testing.T) {
	rpc := rpcURL(t)
	tokenPricer := newClient(t.Context(), cexURL(t), rpc, 3, DefaultTokenRatio)
	ethPrice, err := tokenPricer.queryV5(ETHUSDT)
	require.NoError(t, err)
	t.Logf("ETH price:%v", ethPrice)

	mntPrice, err := tokenPricer.queryV5(MNTUSDT)
	require.NoError(t, err)
	t.Logf("MNT price:%v", mntPrice)
}
