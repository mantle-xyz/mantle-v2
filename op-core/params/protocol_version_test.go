package params

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProtocolVersionWire(t *testing.T) {
	v := ProtocolVersionV0{Build: [8]byte{'r', 'c'}, Major: 9, Minor: 2, Patch: 3, PreRelease: 4}.Encode()
	const wire = `"0x0000000000000000726300000000000000000009000000020000000300000004"`
	got, err := json.Marshal(v)
	require.NoError(t, err)
	require.Equal(t, wire, string(got))
	require.Equal(t, "v9.2.3-4+rc", v.String())
	var out ProtocolVersion
	require.NoError(t, json.Unmarshal([]byte(wire), &out))
	require.Equal(t, v, out)
	require.Error(t, json.Unmarshal([]byte(`"0x09"`), &out))
	require.Equal(t, "v9.0.0", OPStackSupport.String())
}

func TestProtocolVersionComparison(t *testing.T) {
	local := ProtocolVersionV0{Major: 9}.Encode()
	for _, tc := range []struct {
		other ProtocolVersion
		want  ProtocolVersionComparison
	}{
		{ProtocolVersion{}, EmptyVersion},
		{ProtocolVersion{1}, DiffVersionType},
		{ProtocolVersionV0{Major: 9, Build: [8]byte{'a'}}.Encode(), DiffBuild},
		{ProtocolVersionV0{Major: math.MaxUint32}.Encode(), InvalidVersion},
		{local, Matching},
		{ProtocolVersionV0{Major: 8}.Encode(), AheadMajor},
		{ProtocolVersionV0{Major: 10}.Encode(), OutdatedMajor},
		{ProtocolVersionV0{Major: 9, Minor: 1}.Encode(), OutdatedMinor},
		{ProtocolVersionV0{Major: 9, Patch: 1}.Encode(), OutdatedPatch},
		{ProtocolVersionV0{Major: 9, Patch: 1, PreRelease: 1}.Encode(), OutdatedPrerelease},
		{ProtocolVersionV0{Major: 9, Minor: 1, PreRelease: 1}.Encode(), OutdatedPatch},
		{ProtocolVersionV0{Major: 10, PreRelease: 1}.Encode(), OutdatedMinor},
	} {
		require.Equal(t, tc.want, local.Compare(tc.other), tc.other.String())
	}
}
