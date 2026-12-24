package helpers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ethereum-optimism/optimism/op-e2e/actions/helpers"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-service/logpipe"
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
	args = append([]string{"--logs.stdout.format", "json"}, args...)
	cmd := exec.CommandContext(t.Ctx(), host, args...)
	cmd.Dir = workDir
	output, err := cmd.CombinedOutput()
	t.Logf("kona-host output:\n%s", output)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && !fixtureInputs.InteropEnabled {
		// Kona also exits with code 1 on configuration and execution failures.
		// Only classify a rejection for the exact claim passed to this host.
		for line := range bytes.Lines(output) {
			entry := logpipe.ParseRustStructuredLogs(line)
			computed, ok := entry.FieldValue("output_root").(string)
			if ok && entry.LogMessage() == "Failed to validate L2 block" &&
				entry.FieldValue("number") == json.Number(height) &&
				entry.FieldValue("claimed_output_root") == fixtureInputs.L2Claim.Hex() {
				return &claimMismatch{ExitError: exit, computed: computed}
			}
		}
	}
	return err
}

type claimMismatch struct {
	*exec.ExitError
	computed string
}

func ExpectClaimMismatch(computed common.Hash) CheckResult {
	return func(t helpers.Testing, err error) {
		t.Helper()
		var mismatch *claimMismatch
		require.ErrorAs(t, err, &mismatch)
		require.Equal(t, computed.Hex(), mismatch.computed)
	}
}
