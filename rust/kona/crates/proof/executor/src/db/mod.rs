//! This module contains an implementation of an in-memory Trie DB for [`evm2`], that allows for
//! incremental updates through fetching node preimages on the fly during execution.

use crate::errors::{TrieDBError, TrieDBResult};
use alloc::{string::ToString, vec::Vec};
use alloy_consensus::{EMPTY_ROOT_HASH, Header, Sealed};
use alloy_primitives::{Address, B256, U256, keccak256, map::HashMap};
use alloy_rlp::{Decodable, Encodable};
use alloy_trie::TrieAccount;
use kona_mpt::{Nibbles, TrieHinter, TrieNode, TrieNodeError};
// [MANTLE] evm2 in place of revm: the same database interface (accounts, code by hash, storage,
// block hashes) and the same block changeset (`BundleState`).
use evm2::{
    AccountInfo,
    block::bundle_state::{BundleState, StorageSlot},
    bytecode::Bytecode,
    constants::BLOCK_HASH_HISTORY,
    evm::Database,
};

mod traits;
pub use traits::{NoopTrieDBProvider, TrieDBProvider};

/// A Trie DB that caches open state in-memory.
///
/// When accounts that don't already exist within the cached [`TrieNode`] are queried, the database
/// fetches the preimages of the trie nodes on the path to the account using the `PreimageFetcher`
/// (`F` generic). This allows for data to be fetched in a verifiable manner given an initial
/// trusted state root as it is needed during execution.
///
/// The [`TrieDB`] is the database of an evm2 EVM (through [`evm2::evm::Db`]): the block executor
/// tracks the state transitions of the block itself and returns them as a [`BundleState`], which
/// [`Self::state_root`] applies to the trie.
///
/// **Behavior**:
/// - When an account is queried and the trie path has not already been opened by
///   [`Database::get_account`], we fall through to the `PreimageFetcher` to fetch the preimages of
///   the trie nodes on the path to the account. After it has been fetched, the path will be cached
///   until the next call to [`Self::state_root`].
/// - When querying for the code hash of an account, the [`TrieDBProvider`] is consulted to fetch
///   the code hash of the account.
/// - When the block's [`BundleState`] changeset is applied, the trie hash is recomputed with
///   [`Self::state_root`].
/// - When the block hash of a block number is needed via [`Database::get_block_hash`], the
///   `HeaderByHashFetcher` is consulted to walk back to the desired block number by revealing the
///   parent hash of block headers until the desired block number is reached, up to a maximum of
///   [`BLOCK_HASH_HISTORY`] blocks back relative to the current parent block hash.
///
/// **Example Construction**:
/// ```rust
/// use alloy_consensus::{Header, Sealable};
/// use evm2::{block::BlockExecutor, evm::Db};
/// use kona_executor::{NoopTrieDBProvider, TrieDB};
/// use kona_genesis::RollupConfig;
/// use kona_mpt::NoopTrieHinter;
/// use op_evm2::{OpBlockExecutionCtx, OpBlockExecutor, OpEvmEnv, op_precompiles};
///
/// let parent = Header::default().seal_slow();
/// let mut trie_db = TrieDB::new(parent.clone(), NoopTrieDBProvider, NoopTrieHinter);
/// let config = RollupConfig::default();
/// let evm = OpEvmEnv::for_block(parent.inner(), &config, config.l2_chain_id.id())
///     .into_evm(Db::new(&mut trie_db), op_precompiles);
/// let executor = OpBlockExecutor::new(evm, OpBlockExecutionCtx::default(), &config);
///
/// // Execute your block's transactions...
///
/// let output = executor.finish().expect("Failed to finish the block");
/// let state_root = trie_db.state_root(&output.state).expect("Failed to compute state root");
/// ```
#[derive(Debug, Clone)]
pub struct TrieDB<F, H>
where
    F: TrieDBProvider,
    H: TrieHinter,
{
    /// The [`TrieNode`] representation of the root node.
    root_node: TrieNode,
    /// Storage roots of accounts within the trie.
    storage_roots: HashMap<Address, TrieNode>,
    /// The parent block hash of the current block.
    parent_block_header: Sealed<Header>,
    /// The [`TrieDBProvider`]
    pub fetcher: F,
    /// The [`TrieHinter`]
    pub hinter: H,
}

impl<F, H> TrieDB<F, H>
where
    F: TrieDBProvider,
    H: TrieHinter,
{
    /// Creates a new [`TrieDB`] with the given root node.
    pub fn new(parent_block_header: Sealed<Header>, fetcher: F, hinter: H) -> Self {
        Self {
            root_node: TrieNode::new_blinded(parent_block_header.state_root),
            storage_roots: Default::default(),
            parent_block_header,
            fetcher,
            hinter,
        }
    }

    /// Consumes `Self` and takes the current state root of the trie DB.
    pub fn take_root_node(self) -> TrieNode {
        self.root_node
    }

    /// Returns a shared reference to the root [`TrieNode`] of the trie DB.
    pub const fn root(&self) -> &TrieNode {
        &self.root_node
    }

    /// Returns the mapping of [Address]es to storage roots.
    pub const fn storage_roots(&self) -> &HashMap<Address, TrieNode> {
        &self.storage_roots
    }

    /// Returns a reference to the current parent block header of the trie DB.
    pub const fn parent_block_header(&self) -> &Sealed<Header> {
        &self.parent_block_header
    }

    /// Sets the parent block header of the trie DB. Should be called after a block has been
    /// executed and the Header has been created.
    ///
    /// ## Takes
    /// - `parent_block_header`: The parent block header of the current block.
    pub fn set_parent_block_header(&mut self, parent_block_header: Sealed<Header>) {
        self.parent_block_header = parent_block_header;
    }

    /// Applies a [`BundleState`] changeset to the [`TrieNode`] and recomputes the state root hash.
    ///
    /// ## Takes
    /// - `bundle`: The [`BundleState`] changeset to apply to the trie DB.
    ///
    /// ## Returns
    /// - `Ok(B256)`: The new state root hash of the trie DB.
    /// - `Err(_)`: If the state root hash could not be computed.
    pub fn state_root(&mut self, bundle: &BundleState) -> TrieDBResult<B256> {
        debug!(target: "client_executor", "Recomputing state root");

        // Update the accounts in the trie with the changeset.
        self.update_accounts(bundle)?;

        // Recompute the root hash of the trie.
        let root = self.root_node.blind();

        debug!(
            target: "client_executor",
            "Recomputed state root: {root}",
        );

        // Extract the new state root from the root node.
        Ok(root)
    }

    /// Fetches the [`TrieAccount`] of an account from the trie DB.
    ///
    /// ## Takes
    /// - `address`: The address of the account.
    ///
    /// ## Returns
    /// - `Ok(Some(TrieAccount))`: The [`TrieAccount`] of the account.
    /// - `Ok(None)`: If the account does not exist in the trie.
    /// - `Err(_)`: If the account could not be fetched.
    pub fn get_trie_account(&mut self, address: &Address) -> TrieDBResult<Option<TrieAccount>> {
        // Send a hint to the host to fetch the account proof.
        self.hinter
            .hint_account_proof(*address, self.parent_block_header.hash())
            .map_err(|e| TrieDBError::Provider(e.to_string()))?;

        // Fetch the account from the trie.
        let hashed_address_nibbles = Nibbles::unpack(keccak256(address.as_slice()));
        let Some(trie_account_rlp) = self.root_node.open(&hashed_address_nibbles, &self.fetcher)?
        else {
            return Ok(None);
        };

        // Decode the trie account from the RLP bytes.
        TrieAccount::decode(&mut trie_account_rlp.as_ref())
            .map_err(TrieNodeError::RLPError)
            .map_err(Into::into)
            .map(Some)
    }

    /// Caches the storage root of `address` from the parent state if it is not cached yet: the
    /// account's storage root, or the empty root for an account that does not exist.
    ///
    /// `[MANTLE]` evm2 reads storage without loading the account first (`CacheDB::get_storage`
    /// calls [`Database::get_storage`] straight away for an account it has not cached), where
    /// revm always went through `basic`, which is what filled `storage_roots`. Without this, a
    /// slot of an account nothing in the block has loaded reads zero; op-evm2 reads `GasOracle`'s
    /// token ratio that way before every transaction on Mantle.
    ///
    /// When the root is not cached, this sends an account-proof hint. A caller that goes on to
    /// open the storage trie must send its storage-proof hint **after** calling this: an online
    /// host that misses a preimage replays only the last fine-grained hint, and an account proof
    /// carries no storage-trie node, so the host would retry forever (see `get_storage`).
    fn load_storage_root(&mut self, address: &Address) -> TrieDBResult<()> {
        if !self.storage_roots.contains_key(address) {
            let storage_root = self
                .get_trie_account(address)?
                .map_or(EMPTY_ROOT_HASH, |account| account.storage_root);
            self.storage_roots.insert(*address, TrieNode::new_blinded(storage_root));
        }
        Ok(())
    }

    /// Modifies the accounts in the storage trie with the given [`BundleState`] changeset.
    ///
    /// ## Takes
    /// - `bundle`: The [`BundleState`] changeset to apply to the trie DB.
    ///
    /// ## Returns
    /// - `Ok(())` if the accounts were successfully updated.
    /// - `Err(_)` if the accounts could not be updated.
    fn update_accounts(&mut self, bundle: &BundleState) -> TrieDBResult<()> {
        // Sort the storage keys prior to applying the changeset, to ensure that the order of
        // application is deterministic between runs.
        let mut sorted_state =
            bundle.state().iter().map(|(k, v)| (k, keccak256(*k), v)).collect::<Vec<_>>();
        sorted_state.sort_by_key(|(_, hashed_addr, _)| *hashed_addr);

        for (address, hashed_address, bundle_account) in sorted_state {
            if bundle_account.status.is_not_modified() {
                continue;
            }

            // Compute the path to the account in the trie.
            let account_path = Nibbles::unpack(hashed_address.as_slice());

            // A destroyed account's storage is wiped. If the account was re-created
            // (`DestroyedChanged`), the insert below overwrites its leaf: deleting the leaf first
            // gives the same root, but it can collapse a branch onto a sibling node that the block
            // never touches, which no execution witness holds.
            if bundle_account.was_destroyed() {
                self.storage_roots.remove(address);
                if bundle_account.account_info().is_none() {
                    match self.root_node.delete(&account_path, &self.fetcher, &self.hinter) {
                        Ok(()) | Err(TrieNodeError::KeyNotFound) => {}
                        Err(e) => return Err(e.into()),
                    }
                    continue;
                }
            }

            let account_info =
                bundle_account.account_info().ok_or(TrieDBError::MissingAccountInfo)?;

            let mut trie_account = TrieAccount {
                balance: account_info.balance,
                nonce: account_info.nonce,
                code_hash: account_info.code_hash,
                ..Default::default()
            };

            // Update the account's storage root. A destroyed account's storage was wiped above and
            // starts from the empty root; any other account starts from its root in the parent
            // state, whether or not the block loaded it through `get_account`.
            if !bundle_account.was_destroyed() {
                self.load_storage_root(address)?;
            }
            let acc_storage_root = self
                .storage_roots
                .entry(*address)
                .or_insert_with(|| TrieNode::new_blinded(EMPTY_ROOT_HASH));

            // Sort the hashed storage keys prior to applying the changeset, to ensure that the
            // order of application is deterministic between runs.
            let mut sorted_storage = bundle_account
                .storage
                .iter()
                .map(|(k, v)| (keccak256(k.to_be_bytes::<32>()), v))
                .collect::<Vec<_>>();
            sorted_storage.sort_by_key(|(slot, _)| *slot);

            sorted_storage.into_iter().try_for_each(|(hashed_key, value)| {
                Self::change_storage(
                    acc_storage_root,
                    hashed_key,
                    value,
                    &self.fetcher,
                    &self.hinter,
                )
            })?;

            // Recompute the account storage root.
            let root = acc_storage_root.blind();
            trie_account.storage_root = root;

            // RLP encode the trie account for insertion.
            let mut account_buf = Vec::with_capacity(trie_account.length());
            trie_account.encode(&mut account_buf);

            // Insert or update the account in the trie.
            self.root_node.insert(&account_path, account_buf.into(), &self.fetcher)?;
        }

        Ok(())
    }

    /// Modifies a storage slot of an account in the Merkle Patricia Trie.
    ///
    /// ## Takes
    /// - `storage_root`: The storage root of the account.
    /// - `hashed_key`: The hashed storage slot key.
    /// - `value`: The new value of the storage slot.
    /// - `fetcher`: The trie node fetcher.
    /// - `hinter`: The trie hinter.
    ///
    /// ## Returns
    /// - `Ok(())` if the storage slot was successfully modified.
    /// - `Err(_)` if the storage slot could not be modified.
    fn change_storage(
        storage_root: &mut TrieNode,
        hashed_key: B256,
        value: &StorageSlot,
        fetcher: &F,
        hinter: &H,
    ) -> TrieDBResult<()> {
        if !value.is_changed() {
            return Ok(());
        }

        // RLP encode the storage slot value.
        let mut rlp_buf = Vec::with_capacity(value.present_value.length());
        value.present_value.encode(&mut rlp_buf);

        // Insert or update the storage slot in the trie.
        let hashed_slot_key = Nibbles::unpack(hashed_key.as_slice());
        if value.present_value.is_zero() {
            // If the storage slot is being set to zero, prune it from the trie.
            storage_root.delete(&hashed_slot_key, fetcher, hinter)?;
        } else {
            // Otherwise, update the storage slot.
            storage_root.insert(&hashed_slot_key, rlp_buf.into(), fetcher)?;
        }

        Ok(())
    }
}

impl<F, H> Database for TrieDB<F, H>
where
    F: TrieDBProvider,
    H: TrieHinter,
{
    type Error = TrieDBError;

    fn get_account(&mut self, address: &Address) -> Result<Option<AccountInfo>, Self::Error> {
        let address = *address;
        // Fetch the account from the trie.
        let Some(trie_account) = self.get_trie_account(&address)? else {
            // If the account does not exist in the trie, return `Ok(None)`.
            return Ok(None);
        };

        // Insert the account's storage root into the cache.
        self.storage_roots.insert(address, TrieNode::new_blinded(trie_account.storage_root));

        // Return a partial DB account. The storage and code are not loaded out-right, and are
        // loaded optimistically in the `Database` + `DatabaseRef` trait implementations.
        Ok(Some(AccountInfo::new(
            trie_account.balance,
            trie_account.nonce,
            trie_account.code_hash,
            None,
        )))
    }

    fn get_code_by_hash(&mut self, code_hash: &B256) -> Result<Bytecode, Self::Error> {
        // [MANTLE] evm2 asks for the code of every account it loads, the empty code included,
        // where revm skipped the empty code hash. Its preimage is the empty string, which no
        // execution witness carries.
        if *code_hash == alloy_primitives::KECCAK256_EMPTY || code_hash.is_zero() {
            return Ok(Bytecode::new());
        }
        self.fetcher
            .bytecode_by_hash(*code_hash)
            .map(Bytecode::new_raw)
            .map_err(|e| TrieDBError::Provider(e.to_string()))
    }

    fn get_storage(&mut self, address: &Address, index: &U256) -> Result<U256, Self::Error> {
        let (address, index) = (*address, *index);
        // Fetch the account's storage root, loading it from the parent state if the account was
        // not loaded first. A non-existing account has the empty root, so its slots read zero.
        //
        // `[MANTLE]` This must come before the storage-proof hint. `load_storage_root` hints the
        // account proof, and an online host that misses a preimage replays only the last
        // fine-grained hint (`OnlineHostBackend::get_preimage`). With the account proof last, a
        // storage-trie node opened below is never in what the replay fetches (`eth_getProof` with
        // no slots), and the host retries forever. The storage proof also carries the account
        // proof, so hinting it last covers both.
        self.load_storage_root(&address)?;

        // Send a hint to the host to fetch the storage proof.
        self.hinter
            .hint_storage_proof(address, index, self.parent_block_header.hash())
            .map_err(|e| TrieDBError::Provider(e.to_string()))?;
        match self.storage_roots.get_mut(&address) {
            None => Ok(U256::ZERO),
            Some(storage_root) => {
                // Fetch the storage slot from the trie.
                let hashed_slot_key = keccak256(index.to_be_bytes::<32>().as_slice());
                match storage_root.open(&Nibbles::unpack(hashed_slot_key), &self.fetcher)? {
                    Some(slot_value) => {
                        // Decode the storage slot value.
                        let int_slot = U256::decode(&mut slot_value.as_ref())
                            .map_err(TrieNodeError::RLPError)?;
                        Ok(int_slot)
                    }
                    None => {
                        // If the storage slot does not exist, return zero.
                        Ok(U256::ZERO)
                    }
                }
            }
        }
    }

    fn get_block_hash(&mut self, block_number: &U256) -> Result<B256, Self::Error> {
        // evm2 only asks for numbers inside the `BLOCKHASH` window; anything above `u64` is out of
        // range like any other number past the parent.
        let Ok(block_number) = u64::try_from(*block_number) else { return Ok(B256::default()) };
        // Copy the current header
        let mut header = self.parent_block_header.inner().clone();

        // Check if the block number is in range. If not, we can fail early.
        if block_number > header.number ||
            header.number.saturating_sub(block_number) > BLOCK_HASH_HISTORY
        {
            return Ok(B256::default());
        }

        // Walk back the block headers to the desired block number.
        while header.number > block_number {
            header = self
                .fetcher
                .header_by_hash(header.parent_hash)
                .map_err(|e| TrieDBError::Provider(e.to_string()))?;
        }

        Ok(header.hash_slow())
    }
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    use alloy_consensus::Sealable;
    use alloy_primitives::{Bytes, U256, b256};
    use evm2::block::bundle_state::{AccountStatus, BundleAccount};
    use kona_mpt::{NoopTrieHinter, TrieProvider};

    fn new_test_db() -> TrieDB<NoopTrieDBProvider, NoopTrieHinter> {
        TrieDB::new(Header::default().seal_slow(), NoopTrieDBProvider, NoopTrieHinter)
    }

    #[test]
    fn test_trie_db_take_root_node() {
        let db = new_test_db();
        let root_node = db.take_root_node();
        assert_eq!(root_node.blind(), EMPTY_ROOT_HASH);
    }

    #[test]
    fn test_trie_db_root_node_ref() {
        let db = new_test_db();
        let root_node = db.root();
        assert_eq!(root_node.blind(), EMPTY_ROOT_HASH);
    }

    #[test]
    fn test_trie_db_storage_roots() {
        let db = new_test_db();
        let storage_roots = db.storage_roots();
        assert!(storage_roots.is_empty());
    }

    #[test]
    fn test_block_hash_above_range() {
        let mut db = new_test_db();
        db.parent_block_header = Header { number: 10, ..Default::default() }.seal_slow();
        let block_number = 11;
        let block_hash = db.get_block_hash(&U256::from(block_number)).unwrap();
        assert_eq!(block_hash, B256::default());
    }

    #[test]
    fn test_block_hash_below_range() {
        let mut db = new_test_db();
        db.parent_block_header =
            Header { number: BLOCK_HASH_HISTORY + 10, ..Default::default() }.seal_slow();
        let block_number = 0;
        let block_hash = db.get_block_hash(&U256::from(block_number)).unwrap();
        assert_eq!(block_hash, B256::default());
    }

    #[test]
    fn test_block_hash_provider_missing_hash() {
        let mut db = new_test_db();
        db.parent_block_header = Header { number: 10, ..Default::default() }.seal_slow();
        let block_number = 5;
        let block_hash = db.get_block_hash(&U256::from(block_number)).unwrap();
        assert_eq!(
            block_hash,
            b256!("78dec18c6d7da925bbe773c315653cdc70f6444ed6c1de9ac30bdb36cff74c3b")
        );
    }

    fn bundle_with_account(address: Address, account: BundleAccount) -> BundleState {
        let mut state = HashMap::default();
        state.insert(address, account);
        BundleState { state, ..Default::default() }
    }

    // Pre-populate the trie with a live account so that subsequent destroy bundles have
    // something to delete (TrieNode::delete errors on a missing key).
    fn insert_account(db: &mut TrieDB<NoopTrieDBProvider, NoopTrieHinter>, address: Address) {
        let account = BundleAccount::new(
            None,
            Some(AccountInfo { balance: U256::from(100u64), ..Default::default() }),
            Default::default(),
            AccountStatus::InMemoryChange,
        );
        db.state_root(&bundle_with_account(address, account)).unwrap();
    }

    // A plain Destroyed account (info = None) must be absent from the state root.
    #[test]
    fn test_destroyed_account_absent() {
        let mut db = new_test_db();
        let address = Address::repeat_byte(0x01);
        insert_account(&mut db, address);

        let root = db
            .state_root(&bundle_with_account(
                address,
                BundleAccount::new(
                    Some(AccountInfo::default()),
                    None,
                    Default::default(),
                    AccountStatus::Destroyed,
                ),
            ))
            .unwrap();
        assert_eq!(root, EMPTY_ROOT_HASH, "Destroyed account should not appear in trie");
    }

    // A DestroyedChanged account (destroyed then given a new balance) must appear in the state
    // root with its new state.
    #[test]
    fn test_destroyed_changed_account_reinserted() {
        let mut db = new_test_db();
        let address = Address::repeat_byte(0x02);
        insert_account(&mut db, address);

        let new_info =
            AccountInfo { balance: U256::from(1_000_000_000_000_000_000u64), ..Default::default() };
        let root = db
            .state_root(&bundle_with_account(
                address,
                BundleAccount::new(
                    Some(AccountInfo::default()),
                    Some(new_info),
                    Default::default(),
                    AccountStatus::DestroyedChanged,
                ),
            ))
            .unwrap();
        assert_ne!(root, EMPTY_ROOT_HASH, "DestroyedChanged account must be re-inserted into trie");
    }

    // A DestroyedChanged account with new storage slots must have those slots present in the
    // trie — this exercises the or_insert_with(EMPTY_ROOT_HASH) + storage loop path and
    // confirms the old storage is wiped and only new slots survive.
    #[test]
    fn test_destroyed_changed_account_storage_wiped_and_reinserted() {
        use evm2::block::bundle_state::StorageSlot as RvmStorageSlot;

        let mut db = new_test_db();
        let address = Address::repeat_byte(0x04);
        insert_account(&mut db, address);

        // Re-create the account with one new storage slot.
        let mut storage = HashMap::default();
        let slot_key = U256::from(1u64);
        storage.insert(slot_key, RvmStorageSlot::new_changed(U256::ZERO, U256::from(42u64)));
        let new_info =
            AccountInfo { balance: U256::from(1_000_000_000_000_000_000u64), ..Default::default() };
        let root = db
            .state_root(&bundle_with_account(
                address,
                BundleAccount::new(
                    Some(AccountInfo::default()),
                    Some(new_info),
                    storage,
                    AccountStatus::DestroyedChanged,
                ),
            ))
            .unwrap();
        assert_ne!(
            root, EMPTY_ROOT_HASH,
            "DestroyedChanged account with storage must appear in trie"
        );
    }

    // A DestroyedChanged account that was never in the parent trie (e.g. CREATE+SELFDESTRUCT+
    // re-CREATE in a single block) must be inserted as a new leaf.
    #[test]
    fn test_destroyed_changed_new_account_never_in_trie() {
        let mut db = new_test_db();
        let address = Address::repeat_byte(0x05);
        // No insert_account — this address has never existed in the parent trie.

        let new_info =
            AccountInfo { balance: U256::from(1_000_000_000_000_000_000u64), ..Default::default() };
        let root = db
            .state_root(&bundle_with_account(
                address,
                BundleAccount::new(
                    None,
                    Some(new_info),
                    Default::default(),
                    AccountStatus::DestroyedChanged,
                ),
            ))
            .unwrap();
        assert_ne!(
            root, EMPTY_ROOT_HASH,
            "DestroyedChanged account never in parent trie must be re-inserted"
        );
    }

    // A DestroyedAgain account (destroyed, recreated, destroyed again; info = None) must be
    // absent from the state root.
    #[test]
    fn test_destroyed_again_account_absent() {
        let mut db = new_test_db();
        let address = Address::repeat_byte(0x03);
        insert_account(&mut db, address);

        let root = db
            .state_root(&bundle_with_account(
                address,
                BundleAccount::new(
                    Some(AccountInfo::default()),
                    None,
                    Default::default(),
                    AccountStatus::DestroyedAgain,
                ),
            ))
            .unwrap();
        assert_eq!(root, EMPTY_ROOT_HASH, "DestroyedAgain account should not appear in trie");
    }

    /// Serves the preimage of every node in `nodes` except `withheld`.
    struct WitnessProvider {
        nodes: HashMap<B256, Bytes>,
        withheld: B256,
    }

    impl TrieProvider for WitnessProvider {
        type Error = String;

        fn trie_node_by_hash(&self, key: B256) -> Result<TrieNode, Self::Error> {
            let preimage = self
                .nodes
                .get(&key)
                .filter(|_| key != self.withheld)
                .ok_or_else(|| format!("no preimage for {key}"))?;
            TrieNode::decode(&mut preimage.as_ref()).map_err(|e| e.to_string())
        }
    }

    impl TrieDBProvider for WitnessProvider {
        fn bytecode_by_hash(&self, _code_hash: B256) -> Result<Bytes, Self::Error> {
            Ok(Bytes::default())
        }

        fn header_by_hash(&self, _hash: B256) -> Result<Header, Self::Error> {
            Ok(Header::default())
        }
    }

    /// Records the preimage of `node` and of every node below it.
    pub(crate) fn record_preimages(node: &TrieNode, nodes: &mut HashMap<B256, Bytes>) {
        let mut preimage = Vec::new();
        node.encode(&mut preimage);
        nodes.insert(keccak256(&preimage), preimage.into());
        match node {
            TrieNode::Branch { stack } => {
                for child in stack {
                    record_preimages(child, nodes);
                }
            }
            TrieNode::Extension { node, .. } => record_preimages(node, nodes),
            _ => {}
        }
    }

    // A DestroyedChanged account must commit with only the nodes on its own path, which are all
    // that a block's execution witness holds. Deleting its leaf before re-inserting it collapsed
    // the branch it shares with an untouched sibling and needed the sibling's node.
    #[test]
    fn test_destroyed_changed_account_needs_no_sibling_node() {
        let (recreated, sibling) = (Address::repeat_byte(0x0a), Address::repeat_byte(0x0b));
        let live = |balance: u64| {
            BundleAccount::new(
                None,
                Some(AccountInfo { balance: U256::from(balance), ..Default::default() }),
                Default::default(),
                AccountStatus::InMemoryChange,
            )
        };
        let two_accounts = |recreated_balance: u64| BundleState {
            state: [(recreated, live(recreated_balance)), (sibling, live(5))].into_iter().collect(),
            ..Default::default()
        };

        let mut parent = new_test_db();
        let parent_root = parent.state_root(&two_accounts(1)).unwrap();
        let parent_trie = parent.take_root_node();
        // The two keys differ in their first nibble (0x74.. and 0x32..), so the root is a branch
        // whose only children are the two leaves.
        let TrieNode::Branch { stack } = &parent_trie else { panic!("root must be a branch") };
        let sibling_leaf = stack[(keccak256(sibling)[0] >> 4) as usize].blind();
        let mut nodes = HashMap::default();
        record_preimages(&parent_trie, &mut nodes);

        let mut db = TrieDB::new(
            Header { state_root: parent_root, ..Default::default() }.seal_slow(),
            WitnessProvider { nodes, withheld: sibling_leaf },
            NoopTrieHinter,
        );
        let root = db
            .state_root(&bundle_with_account(
                recreated,
                BundleAccount::new(
                    Some(AccountInfo { balance: U256::from(1u64), ..Default::default() }),
                    Some(AccountInfo { balance: U256::from(2u64), ..Default::default() }),
                    Default::default(),
                    AccountStatus::DestroyedChanged,
                ),
            ))
            .expect("committing a DestroyedChanged account must not need its sibling's node");

        assert_eq!(root, new_test_db().state_root(&two_accounts(2)).unwrap());
    }

    /// A parent state holding one account with two storage slots, and a `TrieDB` on top of it
    /// whose provider serves every node of both tries.
    fn db_over_account_with_storage(address: Address) -> TrieDB<WitnessProvider, NoopTrieHinter> {
        let mut parent = new_test_db();
        let parent_root =
            parent.state_root(&bundle_with_account(address, account_with_slots(9))).unwrap();
        let mut nodes = HashMap::default();
        record_preimages(parent.root(), &mut nodes);
        record_preimages(&parent.storage_roots()[&address], &mut nodes);
        TrieDB::new(
            Header { state_root: parent_root, ..Default::default() }.seal_slow(),
            WitnessProvider { nodes, withheld: B256::ZERO },
            NoopTrieHinter,
        )
    }

    /// A live account with slot 1 = 7 and slot 2 = `slot_2`, all written as changes.
    fn account_with_slots(slot_2: u64) -> BundleAccount {
        let storage = [
            (U256::from(1u64), StorageSlot::new_changed(U256::ZERO, U256::from(7u64))),
            (U256::from(2u64), StorageSlot::new_changed(U256::ZERO, U256::from(slot_2))),
        ]
        .into_iter()
        .collect();
        BundleAccount::new(
            None,
            Some(AccountInfo { balance: U256::from(1u64), ..Default::default() }),
            storage,
            AccountStatus::InMemoryChange,
        )
    }

    // evm2 reads a slot without loading its account first: `State::storage_slot_untracked` goes
    // to `CacheDB::get_storage`, which calls `get_storage` straight away for an account it has
    // not cached. op-evm2 reads `GasOracle`'s token ratio that way before every transaction on
    // Mantle. revm always loaded the account first, which is what filled `storage_roots`.
    #[test]
    fn test_storage_read_before_account_load() {
        let address = Address::repeat_byte(0x0c);
        let mut db = db_over_account_with_storage(address);

        assert_eq!(db.get_storage(&address, &U256::from(1u64)).unwrap(), U256::from(7u64));
        assert_eq!(db.get_storage(&address, &U256::from(2u64)).unwrap(), U256::from(9u64));
        assert_eq!(db.get_storage(&address, &U256::from(3u64)).unwrap(), U256::ZERO);
        // An account that is not in the trie still reads zero.
        assert_eq!(
            db.get_storage(&Address::repeat_byte(0x0d), &U256::from(1u64)).unwrap(),
            U256::ZERO
        );
    }

    // Committing a storage change for an account the block never loaded through `get_account`
    // must start from the account's storage root in the parent state, not the empty root.
    #[test]
    fn test_storage_change_without_account_load() {
        let address = Address::repeat_byte(0x0c);
        let mut db = db_over_account_with_storage(address);

        let mut storage = HashMap::default();
        storage.insert(
            U256::from(2u64),
            StorageSlot::new_changed(U256::from(9u64), U256::from(10u64)),
        );
        let root = db
            .state_root(&bundle_with_account(
                address,
                BundleAccount::new(
                    Some(AccountInfo { balance: U256::from(1u64), ..Default::default() }),
                    Some(AccountInfo { balance: U256::from(1u64), ..Default::default() }),
                    storage,
                    AccountStatus::Changed,
                ),
            ))
            .unwrap();

        let expected = new_test_db()
            .state_root(&bundle_with_account(address, account_with_slots(10)))
            .unwrap();
        assert_eq!(root, expected);
    }

    /// Records every hint, in order.
    #[derive(Debug, Clone, Default)]
    struct RecordingHinter(alloc::rc::Rc<core::cell::RefCell<Vec<String>>>);

    impl TrieHinter for RecordingHinter {
        type Error = String;

        fn hint_trie_node(&self, hash: B256) -> Result<(), Self::Error> {
            self.0.borrow_mut().push(format!("trie-node {hash}"));
            Ok(())
        }

        fn hint_account_proof(&self, address: Address, _block_hash: B256) -> Result<(), String> {
            self.0.borrow_mut().push(format!("account {address}"));
            Ok(())
        }

        fn hint_storage_proof(
            &self,
            address: Address,
            slot: U256,
            _block_hash: B256,
        ) -> Result<(), String> {
            self.0.borrow_mut().push(format!("storage {address} {slot}"));
            Ok(())
        }

        fn hint_execution_witness(
            &self,
            _parent_hash: B256,
            _op_payload_attributes: &op_alloy_rpc_types_engine::OpPayloadAttributes,
        ) -> Result<(), String> {
            self.0.borrow_mut().push("execution-witness".to_string());
            Ok(())
        }
    }

    // An online host that misses a preimage replays only the last fine-grained hint. Reading a
    // slot of an account the block has not loaded hints the account proof (to load its storage
    // root) and the storage proof; the storage proof must come last, or the replay fetches no
    // storage-trie node and the host retries forever. Seen on a Mantle Sepolia QA range through
    // `eth_getProof` (`GasOracle` slot 0, read before its account by op-evm2).
    #[test]
    fn test_storage_proof_is_the_last_hint_of_a_storage_read() {
        let address = Address::repeat_byte(0x0c);
        let hints = RecordingHinter::default();
        let db = db_over_account_with_storage(address);
        let mut db = TrieDB::new(db.parent_block_header.clone(), db.fetcher, hints.clone());

        // Account not loaded yet: both hints, storage proof last.
        assert_eq!(db.get_storage(&address, &U256::from(1u64)).unwrap(), U256::from(7u64));
        assert_eq!(
            *hints.0.borrow(),
            [format!("account {address}"), format!("storage {address} 1")]
        );

        // Storage root cached: only the storage proof.
        hints.0.borrow_mut().clear();
        assert_eq!(db.get_storage(&address, &U256::from(2u64)).unwrap(), U256::from(9u64));
        assert_eq!(*hints.0.borrow(), [format!("storage {address} 2")]);

        // An account that is not in the trie: the storage proof is still the last hint.
        let missing = Address::repeat_byte(0x0d);
        hints.0.borrow_mut().clear();
        assert_eq!(db.get_storage(&missing, &U256::from(1u64)).unwrap(), U256::ZERO);
        assert_eq!(hints.0.borrow().last(), Some(&format!("storage {missing} 1")));
    }

    // [MANTLE] A re-created account's storage starts from the empty root, even when the block
    // loaded the account (caching its parent storage root) before destroying it.
    #[test]
    fn test_destroyed_changed_drops_parent_storage() {
        let address = Address::repeat_byte(0x0c);
        let mut db = db_over_account_with_storage(address);
        // Load the account as evm2 does before a SELFDESTRUCT, caching its storage root.
        assert!(db.get_account(&address).unwrap().is_some());
        assert!(db.storage_roots().contains_key(&address));

        let info = AccountInfo { balance: U256::from(5u64), ..Default::default() };
        let root = db
            .state_root(&bundle_with_account(
                address,
                BundleAccount::new(
                    Some(AccountInfo { balance: U256::from(1u64), ..Default::default() }),
                    Some(info.clone()),
                    Default::default(),
                    AccountStatus::DestroyedChanged,
                ),
            ))
            .unwrap();

        let expected = new_test_db()
            .state_root(&bundle_with_account(
                address,
                BundleAccount::new(
                    None,
                    Some(info),
                    Default::default(),
                    AccountStatus::InMemoryChange,
                ),
            ))
            .unwrap();
        assert_eq!(root, expected, "the parent's storage must not survive a re-creation");
    }

    /// Serves the headers of a chain by hash, and no code.
    struct HeaderChainProvider(HashMap<B256, Header>);

    impl TrieProvider for HeaderChainProvider {
        type Error = String;

        fn trie_node_by_hash(&self, key: B256) -> Result<TrieNode, Self::Error> {
            Err(format!("no trie node {key}"))
        }
    }

    impl TrieDBProvider for HeaderChainProvider {
        fn bytecode_by_hash(&self, code_hash: B256) -> Result<Bytes, Self::Error> {
            Err(format!("no code {code_hash}"))
        }

        fn header_by_hash(&self, hash: B256) -> Result<Header, Self::Error> {
            self.0.get(&hash).cloned().ok_or_else(|| format!("no header {hash}"))
        }
    }

    // `get_block_hash` walks the real header chain back from the parent. It serves up to
    // `BLOCK_HASH_HISTORY` blocks back from the parent (44..=300 here); evm2's `BLOCKHASH` in
    // block 301 asks for at most 45..=300, so every number it asks for is served.
    #[test]
    fn test_block_hash_walks_header_chain() {
        let mut chain = vec![Header { number: 0, ..Default::default() }];
        for number in 1..=300u64 {
            let parent_hash = chain.last().unwrap().hash_slow();
            chain.push(Header { number, parent_hash, ..Default::default() });
        }
        let headers = chain.iter().map(|header| (header.hash_slow(), header.clone())).collect();
        let mut db = TrieDB::new(
            chain[300].clone().seal_slow(),
            HeaderChainProvider(headers),
            NoopTrieHinter,
        );

        for number in [300u64, 299, 150, 45, 44] {
            assert_eq!(
                db.get_block_hash(&U256::from(number)).unwrap(),
                chain[number as usize].hash_slow(),
                "block {number}"
            );
        }
        // Past the window, and past the parent.
        assert_eq!(db.get_block_hash(&U256::from(43u64)).unwrap(), B256::ZERO);
        assert_eq!(db.get_block_hash(&U256::from(301u64)).unwrap(), B256::ZERO);
    }

    // [MANTLE] evm2 asks for the code of every account it loads, the empty code included. The
    // empty code has no preimage in a witness, so it must not reach the provider.
    #[test]
    fn test_empty_code_needs_no_preimage() {
        let mut db = TrieDB::new(
            Header::default().seal_slow(),
            HeaderChainProvider(Default::default()),
            NoopTrieHinter,
        );
        assert!(db.get_code_by_hash(&alloy_primitives::KECCAK256_EMPTY).unwrap().is_empty());
        assert!(db.get_code_by_hash(&B256::ZERO).unwrap().is_empty());
        // Any other hash goes to the provider.
        assert!(db.get_code_by_hash(&B256::repeat_byte(1)).is_err());
    }
}
