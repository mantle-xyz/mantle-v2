// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;

interface Vm {
    function getCode(string calldata artifact) external view returns (bytes memory);
    function dumpState(string calldata path) external;
    function envString(string calldata key) external view returns (string memory);
    function etch(address target, bytes calldata code) external;
    function resetNonce(address target) external;
}

/// @notice Execute the selected bundle's L2Genesis, including its constructor.
///         No imports from the local contracts checkout or from the bundle.
contract BundleGenesis {
    Vm internal constant vm = Vm(address(uint160(uint256(keccak256("hevm cheat code")))));

    function runWithBytes(bytes calldata data) external {
        bytes memory code = vm.getCode("forge-artifacts/L2Genesis.s.sol/L2Genesis.json");
        address script;
        assembly {
            script := create(0, add(code, 32), mload(code))
        }
        require(script.code.length != 0, "L2Genesis deployment failed");

        // L2Genesis controls its own pranks, including fork activation.
        (bool success, bytes memory reason) = script.call(data);
        if (!success) {
            assembly {
                revert(add(reason, 32), mload(reason))
            }
        }

        // Leave only the contracts installed by the genesis script.
        vm.etch(script, "");
        vm.resetNonce(script);
        vm.dumpState(vm.envString("MANTLE_L2_ALLOCS"));
    }
}
