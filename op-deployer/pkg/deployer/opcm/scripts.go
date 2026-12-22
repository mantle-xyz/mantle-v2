package opcm

// Scripts contains all the deployment scripts for ease of passing them around
type Scripts struct {
	DeployAlphabetVM            DeployAlphabetVMScript
	DeployAltDA                 DeployAltDAScript
	DeployDisputeGame           DeployDisputeGameScript
	DeployImplementations       DeployImplementationsScript
	DeployMIPS                  DeployMIPSScript
	DeploySuperchain            DeploySuperchainScript
	DeployOPChain               DeployOPChainScript
	ReadImplementationAddresses ReadImplementationAddressesScript
	SetDisputeGameImpl          func(SetDisputeGameImplInput) error
	SetPreinstalls              func() error
}
