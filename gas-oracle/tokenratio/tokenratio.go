package tokenratio

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/log"

	"github.com/go-resty/resty/v2"
)

// Client is an HTTP based TokenPriceClient
type Client struct {
	ctx context.Context

	client              *resty.Client
	uniswapQuoterClient *uniswapClient

	frequency time.Duration

	mu           sync.RWMutex
	lastEthPrice float64
	lastMntPrice float64
	latestRatio  float64
	ready        bool
}

var (
	errHTTPError = errors.New("http error")

	// DefaultTokenRatio is eth_price / mnt_price, 4000 = $1800/$0.45
	DefaultTokenRatio = float64(4000)
	// MaxTokenRatio token_ratio upper bounds
	MaxTokenRatio = float64(100000)
	// MinTokenRatio token_ratio lower bounds
	MinTokenRatio = float64(100)

	// DefaultETHPrice is default eth_price
	// If SwitchOneDollarTokenRatio valid, use DefaultETHPrice to set token_ratio to make mnt_price is 1$
	DefaultETHPrice = float64(1800)
	// ETHPriceMax eth_price upper bounds
	ETHPriceMax = float64(1000000)
	// ETHPriceMin eth_price lower bounds
	ETHPriceMin = float64(100)

	DefaultMNTPrice = 0.45
	// MNTPriceMax mnt_price upper bounds
	MNTPriceMax = float64(100)
	// MNTPriceMin mnt_price lower bounds
	MNTPriceMin = 0.01

	// ETHUSDT used to query eth/usdt price
	ETHUSDT = "ETHUSDT"
	// MNTUSDT used to query mnt/usdt price
	MNTUSDT = "MNTUSDT"
)

// NewClient starts price collection using DefaultTokenRatio.
//
// Deprecated: Use NewClientWithBaseline with the caller's context and the
// unscaled on-chain token ratio.
func NewClient(url, uniswapURL string, frequency uint64) *Client {
	return NewClientWithBaseline(context.Background(), url, uniswapURL, frequency, DefaultTokenRatio)
}

// NewClientWithBaseline starts pricing from an unscaled on-chain ratio. A zero
// baseline bootstraps from the first valid market quote.
func NewClientWithBaseline(ctx context.Context, url, uniswapURL string, frequency uint64, baseline float64) *Client {
	c := newClient(ctx, url, uniswapURL, frequency, baseline)
	if c != nil {
		go c.loop()
	}
	return c
}

const quoteTimeout = 10 * time.Second

func newClient(ctx context.Context, url, uniswapURL string, frequency uint64, baseline float64) *Client {
	if frequency == 0 || frequency > uint64(math.MaxInt64/int64(time.Second)) {
		return nil
	}
	client := resty.New().SetTimeout(quoteTimeout)
	client.SetBaseURL(url)
	client.OnAfterResponse(func(c *resty.Client, r *resty.Response) error {
		statusCode := r.StatusCode()
		if statusCode >= 400 {
			method := r.Request.Method
			url := r.Request.URL
			return fmt.Errorf("%d cannot %s %s: %w", statusCode, method, url, errHTTPError)
		}
		return nil
	})

	uniswapQuoterClient, err := newUniswapClient(ctx, uniswapURL)
	if err != nil {
		return nil
	}

	return &Client{
		ctx:                 ctx,
		client:              client,
		uniswapQuoterClient: uniswapQuoterClient,
		frequency:           time.Duration(frequency) * time.Second,
		latestRatio:         baseline,
	}
}

func (c *Client) loop() {
	timer := time.NewTicker(c.frequency)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			_, err := c.tokenRatio()
			if err != nil {
				log.Error("token ratio", "tokenRatio", err)
			}
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *Client) TokenRatio() float64 {
	ratio, _ := c.LatestQuote()
	return ratio
}

// LatestQuote reports whether the ratio includes a valid market observation.
func (c *Client) LatestQuote() (float64, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.latestRatio, c.ready
}

func (c *Client) tokenRatio() (float64, error) {
	// Todo query token prices concurrent
	var mntPrices, ethPrices []float64
	// get token price from oracle1(dex)
	mntPrice1, ethPrice1 := c.getTokenPricesFromUniswap()
	mntPrices = append(mntPrices, mntPrice1)
	ethPrices = append(ethPrices, ethPrice1)
	log.Info("query prices from oracle1", "mntPrice", mntPrice1, "ethPrice", ethPrice1)

	// get token price from oracle2(cex)
	mntPrice2, ethPrice2 := c.getTokenPricesFromCex()
	mntPrices = append(mntPrices, mntPrice2)
	ethPrices = append(ethPrices, ethPrice2)
	log.Info("query prices from oracle2", "mntPrice", mntPrice2, "ethPrice", ethPrice2)

	// get token price from oracle3(cex)
	// Todo add a third oracle to query prices
	mntPrice3, ethPrice3 := c.getTokenPricesFromCex()
	mntPrices = append(mntPrices, mntPrice3)
	ethPrices = append(ethPrices, ethPrice3)
	log.Info("query prices from oracle3", "mntPrice", mntPrice3, "ethPrice", ethPrice3)

	// median price for eth & mnt
	medianMNTPrice := getMedian(mntPrices)
	medianETHPrice := getMedian(ethPrices)

	return c.publishPrices(medianMNTPrice, medianETHPrice)
}

func (c *Client) publishPrices(mntPrice, ethPrice float64) (float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// A missing leg may use a previous market observation, never a startup default.
	validMNT := mntPrice >= MNTPriceMin && mntPrice <= MNTPriceMax
	validETH := ethPrice >= ETHPriceMin && ethPrice <= ETHPriceMax
	if (!validMNT && !validETH) || (!c.ready && (!validMNT || !validETH)) {
		return 0, errors.New("no valid market quote")
	}
	if !validMNT {
		mntPrice = c.lastMntPrice
	}
	if !validETH {
		ethPrice = c.lastEthPrice
	}
	previous := c.latestRatio
	ratio := c.determineTokenRatio(mntPrice, ethPrice)
	c.lastEthPrice, c.lastMntPrice = ethPrice, mntPrice
	c.latestRatio, c.ready = ratio, true
	log.Info("token ratio", "lastTokenRatio", previous, "latestTokenRatio", ratio)
	return ratio, nil
}

func (c *Client) getTokenPricesFromCex() (float64, float64) {
	ethPrice, err := c.queryV5(ETHUSDT)
	if err != nil {
		log.Warn("get token prices", "query ethPrice error", err)
		return 0, 0
	}
	mntPrice, err := c.queryV5(MNTUSDT)
	if err != nil {
		log.Warn("get token prices", "query mntPrice error", err)
		return 0, ethPrice
	}

	return mntPrice, ethPrice
}

func (c *Client) determineTokenRatio(mntPrice, ethPrice float64) float64 {
	ratio := ethPrice / mntPrice
	if c.latestRatio > 0 {
		ratio = getMax(c.latestRatio*0.95, getMin(c.latestRatio*1.05, ratio))
	}
	return getMax(MinTokenRatio, getMin(MaxTokenRatio, ratio))
}

func getMedian(nums []float64) float64 {
	nonZeros := make([]float64, 0)
	for _, num := range nums {
		if num != 0 {
			nonZeros = append(nonZeros, num)
		}
	}
	sort.Float64s(nonZeros)
	n := len(nonZeros)
	if n == 0 {
		return 0
	}
	if n%2 == 0 {
		return (nonZeros[n/2-1] + nonZeros[n/2]) / 2
	}
	return nonZeros[n/2]
}

func getMax(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func getMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
