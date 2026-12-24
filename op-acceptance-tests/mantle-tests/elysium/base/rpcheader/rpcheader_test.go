package rpcheader

import (
	"encoding/json"
	"testing"

	"github.com/ethereum-optimism/optimism/op-acceptance-tests/mantle-tests/elysium/internal/testhelpers"
	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/presets"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// TestL2RPCHeader_OmitsNewFields checks the raw and decoded Arsia header
// after Amsterdam activates on L1.
func TestL2RPCHeader_OmitsNewFields(gt *testing.T) {
	t := devtest.SerialT(gt)
	sys := presets.NewMantleMinimal(t)
	require := t.Require()
	ctx := t.Ctx()

	// Wait for the L1 to activate Amsterdam (Glamsterdam EL) so the L2 block we
	// inspect is genuinely produced while consuming a Glamsterdam L1.
	l1Config := sys.L1Network.Escape().ChainConfig()
	require.NotNil(l1Config.AmsterdamTime, "L1 AmsterdamTime must be configured")
	testhelpers.WaitForGlamsterdamL1(t, sys.L1EL, *l1Config.AmsterdamTime)

	// Advance the L2 a couple of blocks past the Amsterdam boundary so "latest"
	// resolves to a block whose production overlapped a live Glamsterdam L1.
	start := sys.L2EL.BlockRefByLabel(eth.Unsafe).Number
	sys.L2EL.WaitForUnsafe(func(bi eth.BlockInfo) (bool, error) {
		return bi.NumberU64() >= start+2, nil
	})

	head := sys.L2EL.BlockRefByLabel(eth.Unsafe)

	var fields map[string]json.RawMessage
	err := sys.L2EL.Escape().EthClient().RPC().CallContext(ctx, &fields, "eth_getBlockByNumber", hexutil.EncodeUint64(head.Number), false)
	require.NoError(err)
	require.NotEmpty(fields)
	require.NotContains(fields, "slotNumber")
	require.NotContains(fields, "blockAccessListHash")

	info, err := sys.L2EL.Escape().EthClient().InfoByHash(ctx, head.Hash)
	require.NoError(err, "must read the typed L2 header by hash")
	hdr := info.Header()
	require.Nil(hdr.BlockAccessListHash,
		"L2 (Arsia) header must not carry an EIP-7928 BlockAccessListHash")
	require.Nil(hdr.SlotNumber,
		"L2 (Arsia) header must not carry an EIP-7843 SlotNumber")
}
