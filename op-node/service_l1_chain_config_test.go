package opnode

import (
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"

	nodeflags "github.com/ethereum-optimism/optimism/op-node/flags"
)

func TestNewL1ChainConfig_KnownChains(t *testing.T) {
	logger := log.New()
	app := cli.NewApp()
	ctx := cli.NewContext(app, nil, nil)

	t.Run("mainnet", func(t *testing.T) {
		cfg, err := NewL1ChainConfig(new(big.Int).Set(params.MainnetChainConfig.ChainID), ctx, logger)
		require.NoError(t, err)
		require.Equal(t, params.MainnetChainConfig, cfg)
	})

	t.Run("sepolia", func(t *testing.T) {
		cfg, err := NewL1ChainConfig(new(big.Int).Set(params.SepoliaChainConfig.ChainID), ctx, logger)
		require.NoError(t, err)
		require.Equal(t, params.SepoliaChainConfig, cfg)
	})
}

func TestNewL1ChainConfig_CustomDirectAndEmbeddedAndNil(t *testing.T) {
	logger := log.New()

	testChainID := big.NewInt(424242)

	run := func(t *testing.T, raw string) (*params.ChainConfig, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "chain.json")
		require.NoError(t, os.WriteFile(path, []byte(raw), 0600))
		app := cli.NewApp()
		app.Flags = []cli.Flag{nodeflags.L1ChainConfig}
		var out *params.ChainConfig
		app.Action = func(ctx *cli.Context) error {
			cfg, err := NewL1ChainConfig(testChainID, ctx, logger)
			out = cfg
			return err
		}
		// run with arg: --rollup.l1-chain-config <path>
		err := app.Run([]string{"op-node", "--" + nodeflags.L1ChainConfig.Name, path})
		return out, err
	}

	const prague = `{"target":6,"max":9,"baseFeeUpdateFraction":5007716}`
	const legacy = `{"chainId":424242,"londonBlock":0,"pragueTime":0,"osakaTime":10,"amsterdamTime":30,"ubtTime":40,"enableUBTAtGenesis":true,
		"bpo1Time":20,"blobSchedule":{"prague":` + prague + `,"osaka":` + prague + `,
		"bpo1":{"target":10,"max":15,"baseFeeUpdateFraction":8346193},"amsterdam":` + prague + `,"ubt":` + prague + `}}`
	formats := func(raw string) []string {
		return []string{raw, `{"config":` + raw + `,"alloc":{}}`}
	}
	t.Run("custom", func(t *testing.T) {
		for _, raw := range formats(`{"chainId":424242,"blobSchedule":{}}`) {
			cfg, err := run(t, raw)
			require.NoError(t, err)
			require.Equal(t, testChainID, cfg.ChainID)
			require.NotNil(t, cfg.BlobScheduleConfig)
		}
	})
	t.Run("legacy", func(t *testing.T) {
		for _, raw := range formats(legacy) {
			cfg, err := run(t, raw)
			require.NoError(t, err)
			require.Equal(t, params.DefaultPragueBlobConfig, cfg.BlobScheduleConfig.Prague)
			require.Equal(t, params.DefaultBPO1BlobConfig, cfg.BlobScheduleConfig.BPO1)
			require.Equal(t, uint64(10), *cfg.OsakaTime)
			require.Equal(t, uint64(30), *cfg.AmsterdamTime)
		}
	})
	for _, tc := range []struct{ name, raw, wantErr string }{
		{"missing-id", `{"blobSchedule":{}}`, "missing L1 chain ID"},
		{"wrong-id", `{"chainId":42,"blobSchedule":{}}`, "chain ID mismatch"},
		{"missing-schedule", `{"chainId":424242}`, "blob schedule"},
		{"op-parent", `{"chainId":424242,"optimism":{},"canyonTime":0}`, "OP Stack chain"},
		{"op-with-schedule", `{"chainId":424242,"optimism":{},"blobSchedule":{}}`, "OP Stack chain"},
		{"null-optimism", `{"chainId":424242,"optimism":null}`, "OP Stack chain"},
		{"invalid-ubt-flag", `{"chainId":424242,"blobSchedule":{},"enableUBTAtGenesis":"true"}`, "enableUBTAtGenesis"},
		{"unknown-field", `{"chainId":424242,"blobSchedule":{},"typo":true}`, `unknown field "typo"`},
		{"unknown-fork", `{"chainId":424242,"blobSchedule":{"oska":{}}}`, `unknown field "oska"`},
		{"unknown-parameter", `{"chainId":424242,"blobSchedule":{"ubt":{"typo":1}}}`, `unknown field "typo"`},
		{"no-prague", `{"chainId":424242,"blobSchedule":{"osaka":` + prague + `}}`, "blobSchedule.osaka"},
		{"inactive-prague", `{"chainId":424242,"osakaTime":0,"blobSchedule":{"osaka":` + prague + `,"prague":` + prague + `}}`, "Prague to be active"},
		{"different-osaka", `{"chainId":424242,"blobSchedule":{"prague":` + prague + `,"osaka":{"target":6,"max":9,"baseFeeUpdateFraction":6000000}}}`, "blobSchedule.osaka"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, raw := range formats(tc.raw) {
				cfg, err := run(t, raw)
				require.ErrorContains(t, err, tc.wantErr)
				require.Nil(t, cfg)
			}
		})
	}

	t.Run("nil-chainid-panics", func(t *testing.T) {
		app := cli.NewApp()
		ctx := cli.NewContext(app, nil, nil)
		require.Panics(t, func() {
			_, _ = NewL1ChainConfig(nil, ctx, logger)
		})
	})
}
