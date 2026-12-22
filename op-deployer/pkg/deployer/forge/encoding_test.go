package forge

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
)

func TestProtocolVersionABI(t *testing.T) {
	for _, v := range []any{opparams.OPStackSupport, &opparams.OPStackSupport} {
		typ, err := GoTypeToABIType(reflect.TypeOf(v))
		require.NoError(t, err)
		require.Equal(t, "bytes32", typ)
	}
}
