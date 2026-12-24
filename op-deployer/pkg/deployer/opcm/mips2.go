package opcm

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/forge"
)

type DeployMIPS2Input struct {
	PreimageOracle common.Address
	MipsVersion    *big.Int
}

type DeployMIPS2Output struct {
	MipsSingleton common.Address
}

type DeployMIPSScript forge.DeployScriptWithOutput[DeployMIPS2Input, DeployMIPS2Output]
