package bridge

import (
	"context"
	"math/big"
	"testing"
	"time"

	op_e2e "github.com/ethereum-optimism/optimism/op-e2e"

	optypes "github.com/ethereum-optimism/optimism/op-core/types"
	"github.com/ethereum-optimism/optimism/op-e2e/system/e2esys"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"
)

// TestL2SequencerRPCDepositTx checks that the L2 sequencer will not accept DepositTx type transactions.
// The acceptance of these transactions would allow for arbitrary minting of ETH in L2.
func TestL2SequencerRPCDepositTx(t *testing.T) {
	op_e2e.InitParallel(t)

	// Create our system configuration for L1/L2 and start it
	cfg := e2esys.DefaultSystemConfig(t)
	sys, err := cfg.Start(t)
	require.NoError(t, err, "Error starting up system")

	txSigningKey := sys.Cfg.Secrets.Alice

	// Create a deposit tx to send over RPC.
	rawTx, err := (&optypes.DepositTx{
		SourceHash:          common.Hash{},
		From:                crypto.PubkeyToAddress(txSigningKey.PublicKey),
		To:                  &common.Address{0xff, 0xff},
		Mint:                big.NewInt(1000),
		Value:               big.NewInt(1000),
		Gas:                 100_000,
		IsSystemTransaction: false,
		Data:                nil,
	}).MarshalBinary()
	require.NoError(t, err)

	for _, name := range []string{"sequencer", "verifier"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := sys.NodeClient(name).Client().CallContext(ctx, nil, "eth_sendRawTransaction", hexutil.Bytes(rawTx))
		cancel()
		var rpcErr rpc.Error
		require.ErrorAs(t, err, &rpcErr, "%s must reject a deposit over RPC", name)
	}
}
