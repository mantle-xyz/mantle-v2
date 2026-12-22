//! `[MANTLE]` Mantle's rules on the compared specs, against the reference: the `BVM_ETH` of a
//! deposit, the checks that op-geth makes before it executes a deposit, the deposits that fail
//! before or in execution, the gas refund that a deposit does not get, and the fees, which the
//! token ratio of `GasOracle` scales.
mod common;

use alloy_consensus::TxEip1559;
use alloy_primitives::{
    Address, B256, Bytes, Log, LogData, TxKind, U256, address, bytes, keccak256,
};
use common::{
    Account, COMPARED_SPECS, EarlierTx, Evm2Run, Scenario, Status, assert_parity_after,
    assert_parity_run, ratio_setter_code, run_evm2_after,
};
use op_alloy_consensus::TxDeposit;
use op_evm2::{
    DepositFailure, OpSpecId, OpTypedTx,
    constants::{
        BVM_ETH, GAS_ORACLE_CONTRACT, L1_FEE_RECIPIENT, OPERATOR_FEE_RECIPIENT,
        OPERATOR_FEE_SCALARS_SLOT,
    },
};

const SENDER: Address = address!("0x00000000000000000000000000000000000000a1");
const TARGET: Address = address!("0x00000000000000000000000000000000000000c1");
const GAS_LIMIT: u64 = 200_000;

/// A deposit from [`SENDER`] that mints 10 MNT, with the `BVM_ETH` `eth_value` and
/// `eth_tx_value`.
fn deposit(to: TxKind, eth_value: u64, eth_tx_value: Option<u64>) -> TxDeposit {
    TxDeposit {
        source_hash: B256::repeat_byte(1),
        from: SENDER,
        to,
        mint: U256::from(10),
        value: U256::ZERO,
        gas_limit: GAS_LIMIT,
        is_system_transaction: false,
        eth_value: U256::from(eth_value),
        eth_tx_value: eth_tx_value.map(U256::from),
        input: Bytes::new(),
    }
}

/// `tx` on `spec`, with the `BVM_ETH` contract, where the sender holds `held`, and [`TARGET`]
/// holding `code`.
fn scenario(spec: OpSpecId, tx: TxDeposit, held: u64, code: Bytes) -> Scenario {
    let mut scenario = Scenario::new(spec, SENDER, OpTypedTx::Deposit(tx));
    // The code of the token does not run: a deposit writes its storage directly.
    let mut bvm_eth = Account::with_code(bytes!("00"));
    if held > 0 {
        bvm_eth.storage.insert(balance_slot(SENDER), U256::from(held));
    }
    scenario.state.insert(BVM_ETH, bvm_eth);
    scenario.state.insert(TARGET, Account::with_code(code));
    scenario
}

fn balance_slot(owner: Address) -> U256 {
    op_revm::BvmEth::get_balance_slot(owner)
}

fn bvm_eth_balance(run: &Evm2Run, owner: Address) -> U256 {
    let state = &run.outcome.executed().state;
    state[&BVM_ETH].storage.get(&balance_slot(owner)).copied().unwrap_or_default()
}

fn total_supply(run: &Evm2Run) -> U256 {
    let slot = op_revm::BvmEth::get_total_supply_slot();
    run.outcome.executed().state[&BVM_ETH].storage.get(&slot).copied().unwrap_or_default()
}

fn mint_log(to: Address, value: u64) -> Log {
    let topics = vec![keccak256("Mint(address,uint256)"), to.into_word()];
    bvm_eth_log(topics, value)
}

fn transfer_log(from: Address, to: Address, value: u64) -> Log {
    let topics =
        vec![keccak256("Transfer(address,address,uint256)"), from.into_word(), to.into_word()];
    bvm_eth_log(topics, value)
}

fn bvm_eth_log(topics: Vec<B256>, value: u64) -> Log {
    let data = U256::from(value).to_be_bytes_vec().into();
    Log { address: BVM_ETH, data: LogData::new_unchecked(topics, data) }
}

const fn failed_deposit(run: &Evm2Run) -> Option<DepositFailure> {
    run.result.as_ref().expect("the deposit executes").ext.failed_deposit
}

/// A deposit mints its `eth_value` to the sender, then moves its `eth_tx_value` to the recipient.
#[test]
fn deposit_mints_and_moves_bvm_eth() {
    for spec in COMPARED_SPECS {
        let tx = deposit(TxKind::Call(TARGET), 7, Some(3));
        let run = assert_parity_run(&scenario(spec, tx, 0, Bytes::new()));

        let executed = run.outcome.executed();
        assert_eq!(executed.status, Status::Success, "{spec:?}");
        assert_eq!(executed.logs, [mint_log(SENDER, 7), transfer_log(SENDER, TARGET, 3)]);
        assert_eq!(bvm_eth_balance(&run, SENDER), U256::from(4));
        assert_eq!(bvm_eth_balance(&run, TARGET), U256::from(3));
        assert_eq!(total_supply(&run), U256::from(7));
    }
}

/// A creation moves its `eth_tx_value` to the address that it creates.
#[test]
fn deposit_creation_moves_bvm_eth_to_the_created_address() {
    for spec in COMPARED_SPECS {
        let tx = deposit(TxKind::Create, 5, Some(5));
        let run = assert_parity_run(&scenario(spec, tx, 0, Bytes::new()));

        let created = SENDER.create(0);
        assert_eq!(run.outcome.executed().created, Some(created), "{spec:?}");
        assert_eq!(bvm_eth_balance(&run, created), U256::from(5));
        assert_eq!(bvm_eth_balance(&run, SENDER), U256::ZERO);
    }
}

/// A transfer above what the sender holds after the mint fails the deposit before execution: it
/// keeps the mint, with its `Mint` log, and moves nothing.
#[test]
fn transfer_above_the_bvm_eth_balance_fails_the_deposit_before_execution() {
    for spec in COMPARED_SPECS {
        let tx = deposit(TxKind::Call(TARGET), 2, Some(5));
        let run = assert_parity_run(&scenario(spec, tx, 1, Bytes::new()));

        let executed = run.outcome.executed();
        assert_eq!(executed.status, Status::FailedDeposit, "{spec:?}");
        assert_eq!(executed.gas_used, GAS_LIMIT);
        assert_eq!(executed.logs, [mint_log(SENDER, 2)]);
        assert_eq!(bvm_eth_balance(&run, SENDER), U256::from(3));
        assert_eq!(bvm_eth_balance(&run, TARGET), U256::ZERO);
        assert_eq!(executed.state[&SENDER].nonce, 1);
        assert_eq!(executed.state[&SENDER].balance, U256::from(10));
        assert_eq!(failed_deposit(&run), Some(DepositFailure::BvmEthTransferExceedsBalance));
    }
}

/// A transfer to the sender itself moves nothing and logs nothing, whatever the sender holds.
#[test]
fn transfer_to_the_sender_moves_nothing() {
    for spec in COMPARED_SPECS {
        let tx = deposit(TxKind::Call(SENDER), 2, Some(50));
        let run = assert_parity_run(&scenario(spec, tx, 0, Bytes::new()));

        let executed = run.outcome.executed();
        assert_eq!(executed.status, Status::Success, "{spec:?}");
        assert_eq!(executed.logs, [mint_log(SENDER, 2)]);
        assert_eq!(bvm_eth_balance(&run, SENDER), U256::from(2));
    }
}

/// Zero amounts count as none: the deposit leaves `BVM_ETH` untouched.
#[test]
fn zero_amounts_leave_bvm_eth_untouched() {
    for spec in COMPARED_SPECS {
        let tx = deposit(TxKind::Call(TARGET), 0, Some(0));
        let run = assert_parity_run(&scenario(spec, tx, 0, Bytes::new()));

        let executed = run.outcome.executed();
        assert_eq!(executed.status, Status::Success, "{spec:?}");
        assert!(executed.logs.is_empty());
        assert!(executed.state[&BVM_ETH].storage.is_empty());
    }
}

/// A deposit that reverts or halts in execution is failed, but keeps its `BVM_ETH` and the logs,
/// and reports the gas that it used.
#[test]
fn deposit_failing_in_execution_keeps_its_bvm_eth() {
    // REVERT, and the invalid opcode, which halts.
    for (code, failure) in
        [(bytes!("60006000fd"), DepositFailure::Reverted), (bytes!("fe"), DepositFailure::Halted)]
    {
        for spec in COMPARED_SPECS {
            let tx = deposit(TxKind::Call(TARGET), 7, Some(3));
            let run = assert_parity_run(&scenario(spec, tx, 0, code.clone()));

            let executed = run.outcome.executed();
            assert_eq!(executed.status, Status::FailedDeposit, "{spec:?} {failure:?}");
            assert_eq!(executed.logs, [mint_log(SENDER, 7), transfer_log(SENDER, TARGET, 3)]);
            assert_eq!(bvm_eth_balance(&run, TARGET), U256::from(3));
            assert_eq!(executed.gas_used == GAS_LIMIT, failure == DepositFailure::Halted);
            assert_eq!(failed_deposit(&run), Some(failure));
        }
    }
}

/// A deposit that fails before execution mints its `BVM_ETH`, with the `Mint` log, and moves none.
#[test]
fn deposit_failing_before_execution_only_mints_bvm_eth() {
    let too_little_gas =
        TxDeposit { gas_limit: 20_000, ..deposit(TxKind::Call(TARGET), 4, Some(2)) };
    let oversized = TxDeposit {
        // One byte over the EIP-3860 limit.
        input: vec![0; 49_153].into(),
        gas_limit: 2_000_000,
        ..deposit(TxKind::Create, 4, Some(2))
    };
    let unfundable =
        TxDeposit { value: U256::from(100), ..deposit(TxKind::Call(TARGET), 4, Some(2)) };
    for (tx, failure) in [
        (too_little_gas, DepositFailure::GasLimitTooLow),
        (oversized, DepositFailure::InitCodeSizeLimit),
        (unfundable, DepositFailure::ValueExceedsBalance),
    ] {
        for spec in COMPARED_SPECS {
            let gas_limit = tx.gas_limit;
            let run = assert_parity_run(&scenario(spec, tx.clone(), 0, Bytes::new()));

            let executed = run.outcome.executed();
            assert_eq!(executed.status, Status::FailedDeposit, "{spec:?} {failure:?}");
            assert_eq!(executed.gas_used, gas_limit);
            assert_eq!(executed.logs, [mint_log(SENDER, 4)]);
            assert_eq!(bvm_eth_balance(&run, SENDER), U256::from(4));
            assert_eq!(executed.state[&SENDER].nonce, 1);
            assert_eq!(failed_deposit(&run), Some(failure));
        }
    }
}

/// Execution finds `BVM_ETH` cold after the deposit wrote to it, as in op-geth: reading its balance
/// costs the same gas whether the deposit minted or not.
#[test]
fn execution_finds_bvm_eth_cold() {
    // BALANCE of BVM_ETH, then return the gas left.
    let code = bytes!("73deaddeaddeaddeaddeaddeaddeaddeaddead111131505a60005260206000f3");
    for spec in COMPARED_SPECS {
        let gas_left = |eth_value| {
            let tx = deposit(TxKind::Call(TARGET), eth_value, None);
            let run = assert_parity_run(&scenario(spec, tx, 0, code.clone()));
            run.outcome.executed().output.clone()
        };

        assert_eq!(gas_left(7), gas_left(0), "{spec:?}");
    }
}

/// A deposit gets no gas refund, as in op-geth.
#[test]
fn deposit_gets_no_gas_refund() {
    // Clear slot 0, which earns a refund.
    let code = bytes!("600060005500");
    for spec in COMPARED_SPECS {
        let mut scenario = scenario(spec, deposit(TxKind::Call(TARGET), 0, None), 0, code.clone());
        scenario.state.get_mut(&TARGET).unwrap().storage.insert(U256::ZERO, U256::from(1));
        let run = assert_parity_run(&scenario);

        assert_eq!(run.outcome.executed().status, Status::Success, "{spec:?}");
        assert_eq!(run.result.as_ref().expect("the deposit executes").refunded, 0);
    }
}

const DEPOSITOR: Address = address!("0x00000000000000000000000000000000000000d1");
const FUNDS: U256 = U256::from_limbs([1_000_000_000_000_000_000, 0, 0, 0]);

/// An EIP-1559 call of `to` from [`SENDER`] with `nonce`, `gas_limit` and `input`.
fn user_tx(to: Address, nonce: u64, gas_limit: u64, input: Bytes) -> OpTypedTx {
    OpTypedTx::Eip1559(TxEip1559 {
        chain_id: 10,
        nonce,
        gas_limit,
        max_fee_per_gas: 10,
        max_priority_fee_per_gas: 2,
        to: TxKind::Call(to),
        input,
        ..Default::default()
    })
}

/// An encoding of 100 bytes that is not a deposit's, which the fees are computed from.
fn encoded() -> Bytes {
    [&[0x02][..], &[0xab; 99]].concat().into()
}

fn word(value: u64) -> Bytes {
    U256::from(value).to_be_bytes::<32>().to_vec().into()
}

/// `tx` on `spec` from [`SENDER`], who has [`FUNDS`], at a base fee of 7, with an L1 base fee and
/// an Ecotone scalar, and the token ratio `ratio`. `GasOracle` stores the first calldata word as
/// the ratio, as `setTokenRatio` does.
fn fee_scenario(spec: OpSpecId, tx: OpTypedTx, ratio: u64) -> Scenario {
    let mut scenario = Scenario::new(spec, SENDER, tx);
    scenario.block.basefee = 7;
    scenario.encoded = encoded();
    scenario.state.insert(SENDER, Account::with_balance(FUNDS));
    scenario.set_l1_block_slot(U256::from(1), U256::from(1_000_000));
    scenario.set_l1_block_slot(U256::from(3), U256::from(1_000_000) << 96);
    scenario.state.insert(GAS_ORACLE_CONTRACT, Account::with_code(bytes!("600035600055")));
    scenario.set_token_ratio(U256::from(ratio));
    scenario
}

fn l1_fees(scenario: &Scenario, earlier: &[EarlierTx]) -> Vec<U256> {
    assert_parity_after(scenario, earlier);
    let runs = run_evm2_after(scenario, earlier);
    runs.iter()
        .map(|run| run.result.as_ref().map_or(U256::ZERO, |result| result.ext.l1_fee))
        .collect()
}

/// The L1 data fee is Fjord's fee times the token ratio, and goes to the L1 fee vault.
#[test]
fn l1_data_fee_scales_with_the_token_ratio() {
    for spec in COMPARED_SPECS {
        let fee = |ratio| {
            let scenario = fee_scenario(spec, user_tx(TARGET, 0, 50_000, Bytes::new()), ratio);
            let run = assert_parity_run(&scenario);
            let l1_fee = run.result.as_ref().expect("the call executes").ext.l1_fee;
            let vault = run.outcome.executed().state.get(&L1_FEE_RECIPIENT);
            assert_eq!(vault.map_or(U256::ZERO, |vault| vault.balance), l1_fee);
            l1_fee
        };

        assert_eq!(fee(0), U256::ZERO, "{spec:?}");
        assert!(!fee(1).is_zero(), "{spec:?}");
        assert_eq!(fee(3_000), fee(1) * U256::from(3_000), "{spec:?}");
    }
}

/// A transaction to `GasOracle` that sets the token ratio pays the ratio before it, and the next
/// transaction of the block pays the new one.
#[test]
fn token_ratio_set_in_a_block_applies_from_the_next_transaction() {
    for spec in COMPARED_SPECS {
        let set_ratio = EarlierTx {
            caller: SENDER,
            tx: user_tx(GAS_ORACLE_CONTRACT, 0, 100_000, word(5)),
            encoded: encoded(),
        };
        let scenario = fee_scenario(spec, user_tx(TARGET, 1, 50_000, Bytes::new()), 1);

        let fees = l1_fees(&scenario, &[set_ratio]);

        assert!(!fees[0].is_zero(), "{spec:?}");
        assert_eq!(fees[1], fees[0] * U256::from(5), "{spec:?}");
    }
}

/// Sets the token ratio by calling `GasOracle`, see [`ratio_setter_code`].
const RATIO_SETTER: Address = address!("0x00000000000000000000000000000000000000c2");

/// A token ratio that a contract sets applies from the next transaction too, although no
/// transaction calls `GasOracle` directly: op-geth reads the ratio for every transaction.
#[test]
fn token_ratio_set_by_a_contract_applies_from_the_next_transaction() {
    for spec in COMPARED_SPECS {
        let set_ratio = EarlierTx {
            caller: SENDER,
            tx: user_tx(RATIO_SETTER, 0, 100_000, word(5)),
            encoded: encoded(),
        };
        let mut scenario = fee_scenario(spec, user_tx(TARGET, 1, 50_000, Bytes::new()), 1);
        scenario.state.insert(RATIO_SETTER, Account::with_code(ratio_setter_code()));

        let fees = l1_fees(&scenario, &[set_ratio]);

        assert!(!fees[0].is_zero(), "{spec:?}");
        assert_eq!(fees[1], fees[0] * U256::from(5), "{spec:?}");
    }
}

/// So does a token ratio that a deposit sets after a transaction of a user.
#[test]
fn token_ratio_set_by_a_deposit_applies_from_the_next_transaction() {
    for spec in COMPARED_SPECS {
        let first = EarlierTx {
            caller: SENDER,
            tx: user_tx(TARGET, 0, 50_000, Bytes::new()),
            encoded: encoded(),
        };
        let deposit = OpTypedTx::Deposit(TxDeposit {
            from: DEPOSITOR,
            input: word(5),
            gas_limit: 100_000,
            ..deposit(TxKind::Call(GAS_ORACLE_CONTRACT), 0, None)
        });
        let set_ratio = EarlierTx { caller: DEPOSITOR, tx: deposit, encoded: Bytes::new() };
        let scenario = fee_scenario(spec, user_tx(TARGET, 1, 50_000, Bytes::new()), 1);

        let fees = l1_fees(&scenario, &[first, set_ratio]);

        assert_eq!(fees[2], fees[0] * U256::from(5), "{spec:?}");
    }
}

/// The operator fee is Jovian's for the gas used, after a reservation for the gas limit, and goes
/// to the operator fee vault.
#[test]
fn operator_fee_is_charged_for_the_gas_used() {
    for spec in COMPARED_SPECS {
        let mut scenario = fee_scenario(spec, user_tx(TARGET, 0, 100_000, Bytes::new()), 1);
        // A scalar of 2 and a constant of 1000.
        scenario
            .set_l1_block_slot(OPERATOR_FEE_SCALARS_SLOT, (U256::from(2) << 64) | U256::from(1000));

        let run = assert_parity_run(&scenario);

        let executed = run.outcome.executed();
        let operator_fee = U256::from(executed.gas_used * 2 * 100 + 1000);
        assert_eq!(run.result.as_ref().unwrap().ext.operator_fee, operator_fee, "{spec:?}");
        assert_eq!(executed.state[&OPERATOR_FEE_RECIPIENT].balance, operator_fee);
    }
}
