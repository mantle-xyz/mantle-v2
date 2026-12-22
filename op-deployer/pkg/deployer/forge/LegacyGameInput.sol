// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;

interface GameVm {
    function mockCall(address target, bytes calldata data, bytes calldata result) external;
}

/// @dev Before OP #23664, SetDisputeGameImpl.run read an input contract.
///      Provide its getters on the temporary script address. These calls
///      do not add contracts to the genesis or transactions to the manifest.
library LegacyGameInput {
    struct Input {
        address factory;
        address impl;
        address anchorStateRegistry;
        uint32 gameType;
        bytes gameArgs;
    }

    function resolve(address script, bytes calldata data) internal returns (bytes memory) {
        bytes4 legacy = bytes4(keccak256("run(address)"));
        if (data.length <= 36 || bytes4(data[:4]) != legacy) return data;
        Input memory input = abi.decode(data[4:], (Input));
        GameVm vm = GameVm(address(uint160(uint256(keccak256("hevm cheat code")))));
        vm.mockCall(script, abi.encodeWithSignature("factory()"), abi.encode(input.factory));
        vm.mockCall(script, abi.encodeWithSignature("impl()"), abi.encode(input.impl));
        vm.mockCall(script, abi.encodeWithSignature("anchorStateRegistry()"), abi.encode(input.anchorStateRegistry));
        vm.mockCall(script, abi.encodeWithSignature("gameType()"), abi.encode(input.gameType));
        vm.mockCall(script, abi.encodeWithSignature("gameArgs()"), abi.encode(input.gameArgs));
        return abi.encodeWithSelector(legacy, script);
    }
}
