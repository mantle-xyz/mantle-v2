package forge

import (
	"context"
	_ "embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed LegacyGameInput.sol
var legacyGameInput []byte

const bundleProject = `[profile.default]
script = "scripts"
out = "forge-artifacts"
isolate = false
gas_limit = 9223372036854775807
fs_permissions = [{access="read",path="./forge-artifacts"}, {access="read-write",path="./.testdata"}]
`

// PrepareBundle stages a trusted wrapper and release artifacts in a private
// directory. The caller owns the directory only on success.
func PrepareBundle(ctx context.Context, artifacts fs.FS, scriptName string, source []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "op-deployer-forge-")
	if err != nil {
		return "", err
	}
	if err := stageBundle(ctx, dir, artifacts, scriptName, source); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func stageBundle(ctx context.Context, dir string, artifacts fs.FS, scriptName string, source []byte) error {
	if err := os.Mkdir(filepath.Join(dir, "scripts"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "foundry.toml"), []byte(bundleProject), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", scriptName), source, 0o600); err != nil {
		return err
	}
	if scriptName == "BundleL1.s.sol" || scriptName == "BundleLive.s.sol" {
		if err := os.WriteFile(filepath.Join(dir, "scripts", "LegacyGameInput.sol"), legacyGameInput, 0600); err != nil {
			return err
		}
	}
	if err := copyArtifacts(ctx, artifacts, filepath.Join(dir, "forge-artifacts")); err != nil {
		return fmt.Errorf("prepare contract artifacts: %w", err)
	}

	return nil
}

// Forge writes to its output directory. Stage only contract artifacts, never
// the user's scripts, .env, project settings or shared compiler cache.
func copyArtifacts(ctx context.Context, src fs.FS, dst string) error {
	return fs.WalkDir(src, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if entry.IsDir() {
			if !strings.HasSuffix(name, ".sol") || strings.Contains(name, "/") {
				return fs.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, name), 0o700)
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".json") || !strings.Contains(name, "/") {
			return nil
		}
		data, err := fs.ReadFile(src, name)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, name), data, 0o600)
	})
}

// ScriptEnv keeps process credentials and Foundry overrides out of bundle scripts.
func ScriptEnv() []string {
	env := []string{"FOUNDRY_FFI=false"}
	for _, key := range []string{"HOME", "PATH", "TMPDIR", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		if val, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	return env
}
