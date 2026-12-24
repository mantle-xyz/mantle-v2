package tokenratio

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDEXDiscardsPricesWhenETHUSDTFails(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "eth_call" {
			http.Error(w, "expected eth_call", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if requests.Add(1) == 1 {
			// The first leg returns a non-zero ETH/MNT quote.
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":"0x%064x"}`, req.ID, floatStringToBigInt("4000", 18))
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"error":{"code":-32000,"message":"ETH/USDT unavailable"}}`, req.ID)
	}))
	defer server.Close()

	c := newClient(t.Context(), "", server.URL, 3, DefaultTokenRatio)
	mntUSD, ethUSD := c.getTokenPricesFromUniswap()
	require.EqualValues(t, 2, requests.Load())
	require.Zero(t, mntUSD)
	require.Zero(t, ethUSD)
}

func Test_getTokenPriceFromUniswap(t *testing.T) {
	rpc := rpcURL(t)
	tokenPricer := newClient(t.Context(), "", rpc, 3, DefaultTokenRatio)
	ethPrice, err := tokenPricer.getTokenPriceFromUniswap(wETHAddress, usdtAddress, usdtDecimals)
	require.NoError(t, err)
	t.Logf("ETH price:%v", ethPrice)

	eth2mntPrice, err := tokenPricer.getTokenPriceFromUniswap(wETHAddress, mntTokenAddress, mntTokenDecimals)
	require.NoError(t, err)
	t.Logf("MNT price:%v", ethPrice/eth2mntPrice)
}
