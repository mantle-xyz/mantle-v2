package tokenratio

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Integration tests require external services (Bybit CEX API + Ethereum mainnet RPC for Uniswap).
// Set TOKEN_RATIO_RPC_URL to an Ethereum mainnet RPC endpoint to enable Uniswap tests.
// Set TOKEN_RATIO_CEX_URL to a Bybit API endpoint to enable CEX tests.
// Example:
//
//	TOKEN_RATIO_RPC_URL=https://mainnet.infura.io/v3/<key> go test ./gas-oracle/tokenratio/...

func cexURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("TOKEN_RATIO_CEX_URL")
	if url == "" {
		t.Skip("TOKEN_RATIO_CEX_URL not set, skipping test that requires Bybit CEX API")
	}
	return url
}

func rpcURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("TOKEN_RATIO_RPC_URL")
	if url == "" {
		t.Skip("TOKEN_RATIO_RPC_URL not set, skipping test that requires Ethereum mainnet RPC")
	}
	return url
}

func TestGetTokenPrice(t *testing.T) {
	rpc := rpcURL(t)
	tokenPricer := newClient(t.Context(), cexURL(t), rpc, 3, DefaultTokenRatio)

	ethPrice, err := tokenPricer.queryV5("ETHUSDT")
	require.NoError(t, err)
	t.Logf("ETH price:%v", ethPrice)

	mntPrice, err := tokenPricer.queryV5("MNTUSDT")
	require.NoError(t, err)
	t.Logf("MNT price:%v", mntPrice)

	t.Logf("ratio:%v", ethPrice/mntPrice)
	mntPrice, ethPrice = tokenPricer.getTokenPricesFromCex()
	t.Logf("ETH price:%v", ethPrice)
	t.Logf("MNT price:%v", mntPrice)
	t.Logf("ratio:%v", ethPrice/mntPrice)

	eth2bitPrice, err := tokenPricer.getTokenPriceFromUniswap(wETHAddress, mntTokenAddress, mntTokenDecimals)
	require.NoError(t, err)
	t.Logf("ETH/MNT:%v", eth2bitPrice)

	ethPrice, err = tokenPricer.getTokenPriceFromUniswap(wETHAddress, usdtAddress, usdtDecimals)
	require.NoError(t, err)
	t.Logf("ETH/USDT:%v", ethPrice)
}

func TestGetTokenPriceWithRealTokenRatioMode(t *testing.T) {
	rpc := rpcURL(t)
	tokenPricer := newClient(t.Context(), cexURL(t), rpc, 3, DefaultTokenRatio)

	ratio, err := tokenPricer.tokenRatio()
	require.NoError(t, err)
	t.Logf("ratio:%v", ratio)
}

func TestGetTokenPriceWithOneDollarTokenRatioMode(t *testing.T) {
	rpc := rpcURL(t)
	tokenPricer := newClient(t.Context(), cexURL(t), rpc, 3, DefaultTokenRatio)

	ethPrice, err := tokenPricer.queryV5("ETHUSDT")
	require.NoError(t, err)
	t.Logf("ETH price:%v", ethPrice)

	ratio, err := tokenPricer.tokenRatio()
	require.NoError(t, err)
	t.Logf("ratio:%v", ratio)
}

func TestGetTokenPriceWithOneDollarTokenRatioMode2(t *testing.T) {
	rpc := rpcURL(t)
	tokenPricer := newClient(t.Context(), "", rpc, 3, DefaultTokenRatio)

	_, ethPrice := tokenPricer.getTokenPricesFromUniswap()
	t.Logf("ETH price:%v", ethPrice)

	ratio, err := tokenPricer.tokenRatio()
	require.NoError(t, err)
	t.Logf("ratio:%v", ratio)
}

func TestGetTokenPriceWithOnlySource1(t *testing.T) {
	// uniswapURL is invalid, so can not access correct prices from Uniswap
	tokenPricer := newClient(t.Context(), cexURL(t), "https://mainnet.infura.io/v3/4f4692085f1340c2a645ae04d36c232", 3, DefaultTokenRatio)

	ratio, err := tokenPricer.tokenRatio()
	require.NoError(t, err)
	t.Logf("ratio:%v", ratio)
}

func TestGetTokenPriceWithOnlySource2(t *testing.T) {
	rpc := rpcURL(t)
	// only uniswapURL is valid
	tokenPricer := newClient(t.Context(), "https://api.bybit.co", rpc, 3, DefaultTokenRatio)

	ratio, err := tokenPricer.tokenRatio()
	require.NoError(t, err)
	t.Logf("ratio:%v", ratio)
}

func TestGetTokenPriceWithMNT(t *testing.T) {
	rpc := rpcURL(t)
	tokenPricer := newClient(t.Context(), cexURL(t), rpc, 3, DefaultTokenRatio)

	ratio, err := tokenPricer.tokenRatio()
	require.NoError(t, err)
	t.Logf("ratio:%v", ratio)
}

func Test_getMedian(t *testing.T) {
	result := getMedian([]float64{0, 0, 0})
	require.Equal(t, float64(0), result)

	result = getMedian([]float64{1.1, 0, 0})
	require.Equal(t, 1.1, result)

	result = getMedian([]float64{1.1, 2.1, 0})
	require.Equal(t, 1.6, result)

	result = getMedian([]float64{2.1, 1.1})
	require.Equal(t, 1.6, result)

	result = getMedian([]float64{1.1, 2.1, 3.1})
	require.Equal(t, 2.1, result)

	result = getMedian([]float64{1.1, 3.1, 2.1})
	require.Equal(t, 2.1, result)

	result = getMedian([]float64{1.1, 3.1, 2.1, 4.1})
	require.Equal(t, 2.6, result)
}

func Test_getMax(t *testing.T) {
	result := getMax(1.1, 2.1)
	require.Equal(t, 2.1, result)
}

func Test_getMin(t *testing.T) {
	result := getMin(1.1, 2.1)
	require.Equal(t, 1.1, result)
}

func TestPublishPricesFromChainBaseline(t *testing.T) {
	tests := []struct {
		name     string
		baseline float64
		prices   []float64
		want     []float64
	}{
		{"high chain value", 8000, []float64{8000, 8000}, []float64{8000, 8000}},
		{"low chain value", 2000, []float64{2000, 2000}, []float64{2000, 2000}},
		{"no on-chain baseline", 0, []float64{8000}, []float64{8000}},
		{"adjacent quotes", 4000, []float64{8000, 8000, 2000}, []float64{4200, 4410, 4189.5}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{latestRatio: tc.baseline}
			for _, invalid := range [][2]float64{{0, 0}, {0, 8000}, {1, 0}} {
				_, err := c.publishPrices(invalid[0], invalid[1])
				require.Error(t, err)
				ratio, ready := c.LatestQuote()
				require.False(t, ready)
				require.Equal(t, tc.baseline, ratio)
			}
			for i, price := range tc.prices {
				ratio, err := c.publishPrices(1, price)
				require.NoError(t, err)
				require.InDelta(t, tc.want[i], ratio, 0.00001)
				published, ready := c.LatestQuote()
				require.True(t, ready)
				require.Equal(t, ratio, published)
			}
		})
	}
}

func TestLatestQuoteDuringPublication(t *testing.T) {
	c := &Client{}
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		close(started)
		for range 1000 {
			ratio, ready := c.LatestQuote()
			if (ready && ratio != 8000) || (!ready && ratio != 0) {
				t.Errorf("inconsistent quote: ratio=%g ready=%v", ratio, ready)
				return
			}
		}
	}()
	<-started
	for range 1000 {
		_, err := c.publishPrices(1, 8000)
		require.NoError(t, err)
	}
	<-done
	ratio, ready := c.LatestQuote()
	require.True(t, ready)
	require.Equal(t, 8000.0, ratio)
}

func TestUnusablePricesRemainUnpublished(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"retCode":0,"result":{"list":[{"indexPrice":"invalid"}]}}`)
			return
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	c := newClient(t.Context(), server.URL, server.URL, 3, 8000)
	for range 2 {
		_, err := c.tokenRatio()
		require.Error(t, err)
		quote, ready := c.LatestQuote()
		require.False(t, ready)
		require.Equal(t, float64(8000), quote)
	}
}

func TestQuoteRequestDeadlines(t *testing.T) {
	// A stalled source accepts the request and waits for its cancellation.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	c := newClient(t.Context(), server.URL, server.URL, 3, 8000)
	// Exercise the actual deadlines independently; successful cancellation of
	// one request must not require another source or the service to stop.
	failures := make(chan error, 2)
	go func() { _, err := c.queryV5(ETHUSDT); failures <- err }()
	go func() { _, err := c.getTokenPriceFromUniswap(wETHAddress, usdtAddress, usdtDecimals); failures <- err }()
	for range 2 {
		select {
		case err := <-failures:
			require.ErrorIs(t, err, context.DeadlineExceeded)
		case <-time.After(quoteTimeout + 5*time.Second):
			t.Fatal("quote request exceeded deadline")
		}
	}
}
