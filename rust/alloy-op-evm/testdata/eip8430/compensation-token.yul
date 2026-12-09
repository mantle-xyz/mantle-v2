// Runtime for the first-phase compensation fixture. Each address owns one storage slot.
object "CompensationToken" {
    code {
        if iszero(eq(shr(224, calldataload(0)), 0xa9059cbb)) { revert(0, 0) }
        let amount := calldataload(36)
        let tokenBalance := sload(caller())
        if lt(tokenBalance, amount) {
            mstore8(0, 0x01)
            revert(0, 1)
        }
        sstore(caller(), sub(tokenBalance, amount))
        let recipient := calldataload(4)
        sstore(recipient, add(sload(recipient), amount))
        mstore(0, 1)
        return(0, 32)
    }
}
