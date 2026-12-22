package loadtest

import (
	"fmt"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core"
	"github.com/stretchr/testify/require"
)

func TestBurstRate(t *testing.T) {
	// CI starts at ten invocations per slot. Each successful window adds one.
	a := newAIMD(time.Second, WithBaseRPS(10))
	for range adjustWindow {
		a.Adjust(true)
	}
	require.Equal(t, uint64(11), a.rps.Load())
	for range adjustWindow {
		a.Adjust(false)
	}
	require.Equal(t, uint64(5), a.rps.Load())
	require.True(t, isOverdraftErr(fmt.Errorf("submit: %w", core.ErrInsufficientFunds)))
	require.False(t, isOverdraftErr(core.ErrNonceTooLow))
}
