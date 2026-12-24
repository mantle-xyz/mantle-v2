package artifacts

import (
	"embed"
	"fmt"
	"path/filepath"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts/bundle"
)

//go:embed forge-artifacts
var embedDir embed.FS

// Primary filename for embedded artifacts using zstd compression (.tzst).
const embeddedArtifactsZstdShort = "artifacts.tzst"

func ExtractEmbedded(destDir string) (foundry.StatDirFs, error) {
	f, err := embedDir.Open(filepath.Join("forge-artifacts", embeddedArtifactsZstdShort))
	if err != nil {
		return nil, fmt.Errorf("could not open embedded artifacts %q: %w", embeddedArtifactsZstdShort, err)
	}
	defer f.Close()

	return bundle.Extract(destDir, f)
}
