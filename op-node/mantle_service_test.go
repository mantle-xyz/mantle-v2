package opnode

import (
	"flag"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"github.com/ethereum-optimism/optimism/op-node/rollup"
)

func TestMantleOverridePrecedence(t *testing.T) {
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.Uint64("override.limb", 99, "")
	flags.Uint64("override.elysium", 0, "")
	require.NoError(t, flags.Parse([]string{"--override.limb=0", "--override.elysium=123"}))
	ctx := cli.NewContext(cli.NewApp(), flags, nil)
	fileTime := uint64(42)
	for _, id := range []int64{5000, 50002, 1337} {
		cfg := &rollup.Config{
			L2ChainID: big.NewInt(id), MantleSkadiTime: &fileTime,
			MantleEuboeaTime: &fileTime, MantleLimbTime: &fileTime,
		}
		applyMantleOverrides(ctx, cfg)
		require.Equal(t, uint64(0), *cfg.MantleLimbTime)
		require.Equal(t, uint64(123), *cfg.MantleElysiumTime)
		switch id {
		case 5000:
			require.Equal(t, uint64(1756278000), *cfg.MantleSkadiTime)
			require.Equal(t, cfg.MantleEverestTime, cfg.MantleEuboeaTime)
			require.Nil(t, cfg.MantleHoodiBVMUpgradeTime)
		case 50002:
			require.Equal(t, uint64(0), *cfg.MantleSkadiTime)
			require.Equal(t, uint64(1794380400), *cfg.MantleHoodiBVMUpgradeTime)
		default:
			require.Equal(t, fileTime, *cfg.MantleSkadiTime)
			require.Equal(t, fileTime, *cfg.MantleEuboeaTime)
			require.Nil(t, cfg.MantleEverestTime)
		}
	}
}

func TestRollupConfigSources(t *testing.T) {
	for _, tc := range []struct {
		id    uint64
		skadi uint64
	}{
		{5000, 1_756_278_000},
		{5003, 1_752_649_200},
		{50002, 0},
		{1337, 42},
	} {
		t.Run(fmt.Sprint(tc.id), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rollup.json")
			data := fmt.Sprintf(`{"l2_chain_id":%d,"mantle_skadi_time":42,"mantle_limb_time":88}`, tc.id)
			require.NoError(t, os.WriteFile(path, []byte(data), 0600))
			flags := flag.NewFlagSet("op-node", flag.ContinueOnError)
			flags.String("rollup.config", "", "")
			flags.Uint64("override.limb", 99, "")
			require.NoError(t, flags.Parse([]string{"--rollup.config=" + path, "--override.limb=0"}))
			ctx := cli.NewContext(cli.NewApp(), flags, nil)
			cfg, err := NewRollupConfigFromCLI(log.New(), ctx)
			require.NoError(t, err)
			require.Equal(t, tc.id, cfg.L2ChainID.Uint64())
			require.Equal(t, tc.skadi, *cfg.MantleSkadiTime)
			require.Equal(t, uint64(0), *cfg.MantleLimbTime)
		})
	}

	for network, id := range map[string]uint64{
		"mainnet": 10, "OP-MAINNET": 10, "sepolia": 11155420, "op-sepolia": 11155420,
	} {
		cfg, err := NewRollupConfig(log.New(), network, "")
		require.NoError(t, err)
		require.Equal(t, id, cfg.L2ChainID.Uint64())
	}
	_, err := NewRollupConfig(log.New(), "unknown-network", "")
	require.ErrorContains(t, err, "invalid network")
}
