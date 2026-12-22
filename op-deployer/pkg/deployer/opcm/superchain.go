package opcm

import (
	"github.com/ethereum-optimism/optimism/op-chain-ops/script"
	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
	"github.com/ethereum/go-ethereum/common"
)

type DeploySuperchainInput struct {
	Guardian                   common.Address           `toml:"guardian"`
	ProtocolVersionsOwner      common.Address           `toml:"protocolVersionsOwner"`
	SuperchainProxyAdminOwner  common.Address           `toml:"superchainProxyAdminOwner"`
	Paused                     bool                     `toml:"paused"`
	RecommendedProtocolVersion opparams.ProtocolVersion `toml:"recommendedProtocolVersion"`
	RequiredProtocolVersion    opparams.ProtocolVersion `toml:"requiredProtocolVersion"`
}

type DeploySuperchainOutput struct {
	ProtocolVersionsImpl  common.Address `json:"protocolVersionsImplAddress"`
	ProtocolVersionsProxy common.Address `json:"protocolVersionsProxyAddress"`
	SuperchainConfigImpl  common.Address `json:"superchainConfigImplAddress"`
	SuperchainConfigProxy common.Address `json:"superchainConfigProxyAddress"`
	SuperchainProxyAdmin  common.Address `json:"proxyAdminAddress"`
}

type DeploySuperchainScript script.DeployScriptWithOutput[DeploySuperchainInput, DeploySuperchainOutput]

// NewDeploySuperchainScript loads and validates the DeploySuperchain script contract
func NewDeploySuperchainScript(host *script.Host) (DeploySuperchainScript, error) {
	return script.NewDeployScriptWithOutputFromFile[DeploySuperchainInput, DeploySuperchainOutput](host, "DeploySuperchain.s.sol", "DeploySuperchain")
}

func NewDeploySuperchainForgeCaller(client *forge.Client) forge.ScriptCaller[DeploySuperchainInput, DeploySuperchainOutput] {
	return forge.NewScriptCaller(
		client,
		"scripts/deploy/DeploySuperchain.s.sol:DeploySuperchain",
		"runWithBytes(bytes)",
		&forge.BytesScriptEncoder[DeploySuperchainInput]{TypeName: "DeploySuperchainInput"},
		&forge.BytesScriptDecoder[DeploySuperchainOutput]{TypeName: "DeploySuperchainOutput"},
	)
}
