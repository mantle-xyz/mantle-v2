package predeploys

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func TestL1BlockAddress(t *testing.T) {
	// The L1 attributes deposit is always sent to this protocol address.
	require.Equal(t, common.HexToAddress("0x4200000000000000000000000000000000000015"), L1BlockAddr)
}
