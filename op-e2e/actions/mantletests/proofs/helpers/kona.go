package helpers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ethereum-optimism/optimism/op-e2e/actions/helpers"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/params"
	"github.com/stretchr/testify/require"
)

func writeConfig(t helpers.Testing, path string, cfg any) {
	t.Helper()
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

func RunKonaNative(
	t helpers.Testing,
	workDir string,
	rollupCfgs []*rollup.Config,
	l1chainConfig *params.ChainConfig,
	l1Rpc string,
	l1BeaconRpc string,
	l2Rpcs []string,
	fixtureInputs FixtureInputs,
) error {
	t.Helper()
	host := os.Getenv("KONA_HOST_PATH")
	require.NotEmpty(t, host, "set KONA_HOST_PATH to the Mantle kona-host binary")
	host, err := exec.LookPath(host)
	require.NoError(t, err)
	host, err = filepath.Abs(host)
	require.NoError(t, err)
	require.NotEmpty(t, l2Rpcs)
	require.Len(t, rollupCfgs, len(l2Rpcs))

	paths := make([]string, len(rollupCfgs))
	for i, cfg := range rollupCfgs {
		paths[i] = filepath.Join(workDir, fmt.Sprintf("rollup_%d.json", i))
		writeConfig(t, paths[i], cfg)
	}
	l1Path := filepath.Join(workDir, "l1chain.json")
	writeConfig(t, l1Path, l1chainConfig)
	height := strconv.FormatUint(fixtureInputs.L2BlockNumber, 10)
	var args []string
	if fixtureInputs.InteropEnabled {
		require.NotEmpty(t, fixtureInputs.AgreedPrestate)
		args = []string{"super", "--l2-node-addresses", strings.Join(l2Rpcs, ","),
			"--agreed-l2-pre-state", common.Bytes2Hex(fixtureInputs.AgreedPrestate),
			"--claimed-l2-post-state", fixtureInputs.L2Claim.Hex(), "--claimed-l2-timestamp", height,
			"--rollup-config-paths", strings.Join(paths, ",")}
	} else {
		require.Len(t, l2Rpcs, 1)
		args = []string{"single", "--l2-node-address", l2Rpcs[0],
			"--agreed-l2-head-hash", fixtureInputs.L2Head.Hex(), "--agreed-l2-output-root", fixtureInputs.L2OutputRoot.Hex(),
			"--claimed-l2-output-root", fixtureInputs.L2Claim.Hex(), "--claimed-l2-block-number", height,
			"--rollup-config-path", paths[0]}
	}
	args = append(args, "--native", "--l1-node-address", l1Rpc, "--l1-beacon-address", l1BeaconRpc,
		"--l1-head", fixtureInputs.L1Head.Hex(), "--l1-config-path", l1Path)
	cmd := exec.CommandContext(t.Ctx(), host, args...)
	cmd.Dir = workDir
	var out bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &out)
	cmd.Stderr = cmd.Stdout

	err = cmd.Run()
	// This branch's kona-host has no client to check the claim with (rust/MANTLE_CHANGES.md §3.16).
	if strings.Contains(out.String(), "native mode is not supported") {
		t.Skip("kona-host has no native mode")
	}
	return err
}
