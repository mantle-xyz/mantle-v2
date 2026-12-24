package oracle

import (
	"context"
	"fmt"

	"github.com/ethereum-optimism/optimism/gas-oracle/tokenratio"
	"github.com/ethereum/go-ethereum/ethclient"
)

type TokenRatioClient struct {
	l1Client   *ethclient.Client
	l2Client   *ethclient.Client
	tokenRatio *tokenratio.Client
}

// NewTokenRatioClient starts price collection using the default token ratio.
//
// Deprecated: Use NewGasPriceOracle to start from the on-chain token ratio and
// stop price collection with the oracle.
func NewTokenRatioClient(ethereumHttpUrl, layerTwoHttpUrl, tokenRatioCexURL, tokenRatioDexURL string, tokenRatioUpdateFrequencySecond uint64) (*TokenRatioClient, error) {
	backends, err := dialBackends(context.Background(), ethereumHttpUrl, layerTwoHttpUrl)
	if err != nil {
		return nil, err
	}
	tokenRatio := tokenratio.NewClient(tokenRatioCexURL, tokenRatioDexURL,
		tokenRatioUpdateFrequencySecond)
	if tokenRatio == nil {
		backends.l1Client.Close()
		backends.l2Client.Close()
		return nil, fmt.Errorf("invalid token price client")
	}
	backends.tokenRatio = tokenRatio
	return backends, nil
}

func dialBackends(ctx context.Context, l1URL, l2URL string) (*TokenRatioClient, error) {
	l1, err := ethclient.DialContext(ctx, l1URL)
	if err != nil {
		return nil, err
	}
	l2, err := ethclient.DialContext(ctx, l2URL)
	if err != nil {
		l1.Close()
		return nil, err
	}
	return &TokenRatioClient{l1Client: l1, l2Client: l2}, nil
}
