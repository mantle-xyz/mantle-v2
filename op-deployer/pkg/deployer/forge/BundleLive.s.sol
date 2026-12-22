// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;

import {LegacyGameInput} from "./LegacyGameInput.sol";

interface Vm {
    function getCode(string calldata artifact) external view returns (bytes memory);
    function envString(string calldata key) external view returns (string memory);
    function getNonce(address account) external view returns (uint64);
}

/// @notice Run the selected release script on a fork with the original sender.
///         Forge 1.8 omits empty dry-run files. Report the nonce range so a
///         missing or partial manifest cannot be mistaken for an empty run.
contract BundleLive {
    Vm internal constant vm = Vm(address(uint160(uint256(keccak256("hevm cheat code")))));

    function runWithBytes(bytes calldata data) external returns (uint64, uint64, bytes memory) {
        bytes memory code = vm.getCode(vm.envString("OP_DEPLOYER_ARTIFACT"));
        address script;
        assembly {
            script := create(0, add(code, 32), mload(code))
        }
        require(script.code.length != 0, "L1 script deployment failed");

        uint64 first = vm.getNonce(msg.sender);
        (bool success, bytes memory result) = script.delegatecall(LegacyGameInput.resolve(script, data));
        if (!success) {
            assembly {
                revert(add(result, 32), mload(result))
            }
        }
        return (first, vm.getNonce(msg.sender), result);
    }
}
