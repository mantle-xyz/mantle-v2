package superchain

import (
	"archive/zip"
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoaderErrors(t *testing.T) {
	_, err := NewChainConfigLoader([]byte("invalid zip"))
	require.ErrorContains(t, err, "opening zip")

	// A missing genesis must not invalidate the independently cached config.
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, data := range map[string]string{
		"dictionary":              "",
		"chains.json":             `{"10":{"name":"op","network":"mainnet"}}`,
		"configs/mainnet/op.toml": "chain_id = 10",
	} {
		file, err := w.Create(name)
		require.NoError(t, err)
		_, err = file.Write([]byte(data))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	loader, err := NewChainConfigLoader(buf.Bytes())
	require.NoError(t, err)
	chain, err := loader.GetChain(10)
	require.NoError(t, err)
	_, err = chain.GenesisData()
	require.ErrorContains(t, err, "opening compressed genesis")
	cfg, err := chain.Config()
	require.NoError(t, err)
	require.Equal(t, uint64(10), cfg.ChainID)
	_, err = loader.GetSuperchain("missing")
	require.Error(t, err)
}
