//go:build cgo

package fees

import (
	"testing"

	"github.com/ethereum-optimism/optimism/op-core/fees/internal/cfastlz"
)

func TestFlzCompressLenC(t *testing.T) {
	checkFlzCompressLen(t, func(data []byte) uint32 {
		return uint32(len(cfastlz.Compress(data)))
	})
}
