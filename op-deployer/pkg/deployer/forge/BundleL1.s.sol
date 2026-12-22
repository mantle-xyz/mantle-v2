// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;

import {LegacyGameInput} from "./LegacyGameInput.sol";

interface Vm {
    function getCode(string calldata artifact) external view returns (bytes memory);
    function loadAllocs(string calldata path) external;
    function dumpState(string calldata path) external;
    function envString(string calldata key) external view returns (string memory);
    function writeFileBinary(string calldata path, bytes calldata data) external;
    function getNonce(address account) external view returns (uint64);
    function etch(address target, bytes calldata code) external;
    function resetNonce(address target) external;
}

/// @notice Apply OP's DeployState load/dump convention to existing Mantle
///         release artifacts, which predate the Solidity hooks.
contract BundleL1 {
    Vm internal constant vm = Vm(address(uint160(uint256(keccak256("hevm cheat code")))));

    function runWithBytes(bytes calldata data) external {
        vm.loadAllocs(vm.envString("OP_DEPLOYER_STATE_IN"));
        bytes memory code = vm.getCode(vm.envString("OP_DEPLOYER_ARTIFACT"));
        address script;
        assembly {
            script := create(0, add(code, 32), mload(code))
        }
        require(script.code.length != 0, "L1 script deployment failed");

        // Preserve the sender without a prank, which would conflict with vm.broadcast.
        (bool success, bytes memory result) = script.delegatecall(LegacyGameInput.resolve(script, data));
        if (!success) {
            assembly {
                revert(add(result, 32), mload(result))
            }
        }
        vm.etch(script, "");
        vm.resetNonce(script);
        vm.dumpState(vm.envString("OP_DEPLOYER_STATE_OUT"));

        // Forge omits the sender from dumpState. Keep its nonce and balance
        // together with the ABI return bytes for the next deployment stage.
        vm.writeFileBinary(
            vm.envString("OP_DEPLOYER_SENDER_OUT"),
            abi.encodePacked(vm.getNonce(msg.sender), msg.sender.balance, result)
        );
    }
}
