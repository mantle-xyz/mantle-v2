// Package devstackenv selects the L1 geth binary for Elysium acceptance tests.
package devstackenv

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/ethereum-optimism/optimism/op-devstack/sysgo"
)

// Configure selects the pinned L1 geth before SysGo constructs its options.
// Explicit runner settings take precedence. The returned function restores the environment.
func Configure() func() {
	if _, ok := os.LookupEnv(sysgo.DevstackL1ELKindEnvVar); ok {
		return func() {}
	}
	if execPath, ok := os.LookupEnv(sysgo.GethExecPathEnvVar); ok {
		if strings.TrimSpace(execPath) == "" {
			panic(fmt.Sprintf("%s is set but empty", sysgo.GethExecPathEnvVar))
		}
		_ = os.Setenv(sysgo.DevstackL1ELKindEnvVar, "geth")
		return func() {
			_ = os.Unsetenv(sysgo.DevstackL1ELKindEnvVar)
		}
	}

	output, err := exec.Command("mise", "which", "geth").Output()
	if err != nil {
		panic(fmt.Sprintf("Elysium L1 geth lookup failed: %v. Run mise install http:geth or set %s to the geth executable", err, sysgo.GethExecPathEnvVar))
	}
	execPath := strings.TrimSpace(string(output))
	if execPath == "" {
		panic(fmt.Sprintf("mise which geth returned an empty path. Set %s to the geth executable", sysgo.GethExecPathEnvVar))
	}
	fmt.Println("elysium: using mise-installed geth as the L1 EL:", execPath)

	_ = os.Setenv(sysgo.GethExecPathEnvVar, execPath)
	_ = os.Setenv(sysgo.DevstackL1ELKindEnvVar, "geth")
	return func() {
		_ = os.Unsetenv(sysgo.GethExecPathEnvVar)
		_ = os.Unsetenv(sysgo.DevstackL1ELKindEnvVar)
	}
}
