package sysgo

import (
	"context"

	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/geth"
	gn "github.com/ethereum/go-ethereum/node"
	"github.com/ethereum/go-ethereum/rpc"
)

func dialEngine(ctx context.Context, endpoint string, jwtSecret [32]byte) (*geth.EngineClient, error) {
	engineCl, err := rpc.DialOptions(ctx, endpoint, rpc.WithHTTPAuth(gn.NewJWTAuth(jwtSecret)))
	if err != nil {
		return nil, err
	}
	return geth.NewEngineClient(engineCl), nil
}
