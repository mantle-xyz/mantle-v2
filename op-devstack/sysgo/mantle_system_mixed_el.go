package sysgo

import (
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/ethereum-optimism/optimism/op-devstack/devtest"
	"github.com/ethereum-optimism/optimism/op-devstack/stack"
)

var rethCommitLine = regexp.MustCompile(`(?m)^Commit SHA: ([0-9a-f]{7,40})\r?$`)

func rethCommit(p devtest.P, pathEnv string) string {
	path := os.Getenv(pathEnv)
	p.Require().NotEmpty(path, "%s must point to a Mantle reth executable", pathEnv)
	version, err := exec.CommandContext(p.Ctx(), path, "--version").Output()
	p.Require().NoError(err, "read %s version from %s", pathEnv, path)
	commit := rethCommitLine.FindStringSubmatch(string(version))
	p.Require().Len(commit, 2, "missing Git commit in %s --version: %s", path, version)
	p.Logger().Info("Mixed EL binary", "role", pathEnv, "path", path, "commit", commit[1])
	return commit[1]
}

// MantleMixedELSystem runs a candidate sequencer and two verifiers on the same L1.
// The verifiers have no P2P links; both must derive the chain from the batcher data.
func MantleMixedELSystem() stack.Option[*Orchestrator] {
	ids := NewDefaultMantleSingleChainTwoVerifiersSystemIDs(DefaultL1ID, DefaultL2AID)
	const candidateEnv, baselineEnv = "OP_RETH_EXEC_PATH", "OP_RETH_BASELINE_EXEC_PATH"
	return stack.Combine(
		stack.BeforeDeploy(func(o *Orchestrator) {
			candidate, baseline := rethCommit(o.P(), candidateEnv), rethCommit(o.P(), baselineEnv)
			o.P().Require().False(strings.HasPrefix(candidate, baseline) || strings.HasPrefix(baseline, candidate),
				"candidate and baseline must be distinct reth revisions: %s / %s", candidate, baseline)
		}),
		defaultMantleMinimalSystemOpts(&ids.DefaultMinimalSystemIDs, &DefaultMinimalSystemIDs{},
			withOpReth(ids.L2EL, candidateEnv, []string{"--engine.persistence-threshold=0", "--engine.memory-block-buffer-target=0"})),
		WithOpGeth(ids.L2ELB),
		WithOpNode(ids.L2CLB, ids.L1CL, ids.L1EL, ids.L2ELB),
		withOpReth(ids.L2ELC, baselineEnv, nil),
		WithOpNode(ids.L2CLC, ids.L1CL, ids.L1EL, ids.L2ELC),
	)
}
