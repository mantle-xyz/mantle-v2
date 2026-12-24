// Package bundle provides the OP network presets shipped with Mantle op-geth v1.6.4.
// The archive is checked in so clean builds do not require a registry checkout.
package bundle

import (
	"crypto/sha256"
	_ "embed"
	"fmt"

	"github.com/ethereum-optimism/optimism/op-core/superchain"
)

//go:embed superchain-configs.zip
var data []byte

// Registry commit 720185c32b0599fa31b14f101cbc990ec39c0a36.
const snapshotSHA256 = "5b0ca0ede4cfa5711cc1f4cc4a6025168a6cbbcf95a906745e697ce18baea593"

var builtIn = load()

// Chains indexes the read-only registry by L2 chain ID.
var Chains = builtIn.Chains

func load() *superchain.ChainConfigLoader {
	if sum := fmt.Sprintf("%x", sha256.Sum256(data)); sum != snapshotSHA256 {
		panic("superchain: unexpected registry snapshot SHA256 " + sum)
	}
	loader, err := superchain.NewChainConfigLoader(data)
	if err != nil {
		panic(err)
	}
	return loader
}

func GetChain(chainID uint64) (*superchain.Chain, error) {
	return builtIn.GetChain(chainID)
}

func GetSuperchain(network string) (superchain.Superchain, error) {
	return builtIn.GetSuperchain(network)
}

func ChainNames() []string { return builtIn.ChainNames() }

func ChainIDByName(name string) (uint64, error) {
	return builtIn.ChainIDByName(name)
}

func GetDepset(chainID uint64) (map[string]superchain.Dependency, error) {
	return builtIn.GetDepset(chainID)
}
