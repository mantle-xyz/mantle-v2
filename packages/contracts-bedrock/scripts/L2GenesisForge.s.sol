// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;

import { L2Genesis } from "scripts/L2Genesis.s.sol";

/// @notice Offline entry point for generating the L2 allocation with Forge.
contract L2GenesisForge is L2Genesis {
    function runWithBytes(bytes calldata _input) external {
        run(abi.decode(_input, (Input)));
        vm.dumpState(vm.envString("MANTLE_L2_ALLOCS"));
    }
}
