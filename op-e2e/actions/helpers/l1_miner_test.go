package helpers

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils"
	"github.com/ethereum-optimism/optimism/op-e2e/e2eutils/transactions"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testlog"
)

func TestL1Miner_BuildBlock(gt *testing.T) {
	t := NewDefaultTesting(gt)
	dp := e2eutils.MakeDeployParams(t, DefaultRollupTestParams())
	_, genesis, _ := e2eutils.SetupMantleL1(t, dp, DefaultAlloc)
	log := testlog.Logger(t, log.LevelDebug)
	miner := NewL1Miner(t, log, genesis)
	t.Cleanup(func() {
		_ = miner.Close()
	})

	cl := miner.EthClient()
	t.Cleanup(cl.Close)
	signer := types.LatestSigner(genesis.Config)

	// send a tx to the miner
	tx := types.MustSignNewTx(dp.Secrets.Alice, signer, &types.DynamicFeeTx{
		ChainID:   genesis.Config.ChainID,
		Nonce:     0,
		GasTipCap: big.NewInt(2 * params.GWei),
		GasFeeCap: new(big.Int).Add(miner.l1Chain.CurrentBlock().BaseFee, big.NewInt(2*params.GWei)),
		Gas:       params.TxGas,
		To:        &dp.Addresses.Bob,
		Value:     e2eutils.Ether(2),
	})
	require.NoError(gt, cl.SendTransaction(t.Ctx(), tx))

	// make an empty block, even though a tx may be waiting
	miner.ActL1StartBlock(10)(t)
	miner.ActL1EndBlock(t)
	header := miner.l1Chain.CurrentBlock()
	bl := miner.l1Chain.GetBlockByHash(header.Hash())
	require.Equal(t, uint64(1), bl.NumberU64())
	require.Zero(gt, bl.Transactions().Len())

	// now include the tx when we want it to
	miner.ActL1StartBlock(10)(t)
	miner.ActL1IncludeTx(dp.Addresses.Alice)(t)
	require.Equal(t, genesis.GasLimit-params.TxGas, miner.RemainingBlockGas())
	miner.ActL1EndBlock(t)
	header = miner.l1Chain.CurrentBlock()
	bl = miner.l1Chain.GetBlockByHash(header.Hash())
	require.Equal(t, uint64(2), bl.NumberU64())
	require.Equal(t, 1, bl.Transactions().Len())
	require.Equal(t, tx.Hash(), bl.Transactions()[0].Hash())
	require.Equal(t, params.TxGas, bl.GasUsed())

	// now make a replica that syncs these two blocks from the miner
	replica := NewL1Replica(t, log, genesis)
	t.Cleanup(func() {
		_ = replica.Close()
	})
	replica.ActL1Sync(miner.CanonL1Chain())(t)
	replica.ActL1Sync(miner.CanonL1Chain())(t)
	require.Equal(t, replica.l1Chain.CurrentBlock().Hash(), miner.l1Chain.CurrentBlock().Hash())
}

// Exercise both versions of the sidecar at the Osaka boundary. Identical
// blobs in different transactions must remain separately addressable.
func TestL1Miner_BlobIndicesAcrossOsaka(gt *testing.T) {
	t := NewDefaultTesting(gt)
	dp := e2eutils.MakeMantleDeployParams(t, DefaultRollupTestParams())
	osaka := hexutil.Uint64(2 * L1SlotTime)
	dp.DeployConfig.L1OsakaTimeOffset = &osaka
	_, genesis, _ := e2eutils.SetupMantleL1(t, dp, DefaultAlloc)
	miner := NewL1Miner(t, testlog.Logger(t, log.LevelDebug), genesis)
	t.Cleanup(func() { _ = miner.Close() })
	signer := types.LatestSigner(genesis.Config)
	for i := range 2 {
		miner.ActL1StartBlock(L1SlotTime)(t)
		var hashes []eth.IndexedBlobHash
		for j := range 2 {
			data := transactions.CreateEmptyBlobTx(true, genesis.Config.ChainID.Uint64())
			data.Nonce = uint64(2*i + j)
			if i == 1 {
				require.NoError(t, data.Sidecar.ToV1())
			}
			tx := types.MustSignNewTx(dp.Secrets.Alice, signer, data)
			receipt := miner.IncludeTx(t, tx)
			require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
			hashes = append(hashes, eth.IndexedBlobHash{Index: uint64(j), Hash: tx.BlobHashes()[0]})
		}
		block := miner.ActL1EndBlock(t)
		require.Equal(t, i == 1, genesis.Config.IsOsaka(block.Number(), block.Time()))
		require.Equal(t, uint64(2*params.BlobTxBlobGasPerBlob), *block.BlobGasUsed())
		blobs, err := miner.BlobStore().GetBlobs(t.Ctx(), eth.L1BlockRef{Time: block.Time()}, hashes)
		require.NoError(t, err)
		require.Len(t, blobs, 2)
	}
}

func TestL1Miner_WithdrawalRequest(gt *testing.T) {
	t := NewDefaultTesting(gt)
	dp := e2eutils.MakeMantleDeployParams(t, DefaultRollupTestParams())
	_, genesis, _ := e2eutils.SetupMantleL1(t, dp, DefaultAlloc)
	miner := NewL1Miner(t, testlog.Logger(t, log.LevelDebug), genesis)
	t.Cleanup(func() { _ = miner.Close() })

	// EIP-7002 encodes a 48-byte public key followed by a big-endian amount.
	data := make([]byte, 56)
	data[0], data[55] = 0x42, 1
	tx := types.MustSignNewTx(dp.Secrets.Alice, types.LatestSigner(genesis.Config), &types.DynamicFeeTx{
		ChainID:   genesis.Config.ChainID,
		To:        &params.WithdrawalQueueAddress,
		Data:      data,
		Value:     big.NewInt(1),
		Gas:       500_000,
		GasTipCap: big.NewInt(2 * params.GWei),
		GasFeeCap: big.NewInt(200 * params.GWei),
	})
	miner.ActL1StartBlock(L1SlotTime)(t)
	receipt := miner.IncludeTx(t, tx)
	require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
	block := miner.ActL1EndBlock(t)

	// Requests include the sender and a little-endian amount. The next
	// block must not see the same request a second time.
	request := append([]byte{0x01}, dp.Addresses.Alice.Bytes()...)
	request = append(request, data[:48]...)
	request = append(request, 1, 0, 0, 0, 0, 0, 0, 0)
	want := types.CalcRequestsHash([][]byte{request})
	require.Equal(t, &want, block.Header().RequestsHash)
	require.Equal(t, &types.EmptyRequestsHash, miner.ActEmptyBlock(t).Header().RequestsHash)
}

func TestL1Miner_BuildAmsterdamBlocks(gt *testing.T) {
	for name, offset := range map[string]hexutil.Uint64{"AtGenesis": 0, "AtTransition": 2 * L1SlotTime} {
		gt.Run(name, func(gt *testing.T) {
			t := NewDefaultTesting(gt)
			dp := e2eutils.MakeMantleDeployParams(t, DefaultRollupTestParams())
			dp.DeployConfig.L1AmsterdamTimeOffset = &offset
			_, genesis, _ := e2eutils.SetupMantleL1(t, dp, DefaultAlloc)
			logger := testlog.Logger(t, log.LevelDebug)
			miner := NewL1Miner(t, logger, genesis)
			t.Cleanup(func() { _ = miner.Close() })
			replica := NewL1Replica(t, logger, genesis)
			t.Cleanup(func() { _ = replica.Close() })

			signer := types.LatestSigner(genesis.Config)
			var nonce uint64
			// Two transactions exercise distinct access indices. Skip one slot
			// after activation so the slot cannot be derived from block height.
			for _, slot := range []uint64{1, 2, 4} {
				timestamp := genesis.Timestamp + slot*L1SlotTime
				miner.ActL1StartBlock(timestamp - miner.L1Chain().CurrentHeader().Time)(t)
				for range 2 {
					tx := types.MustSignNewTx(dp.Secrets.Alice, signer, &types.DynamicFeeTx{
						ChainID:   genesis.Config.ChainID,
						Nonce:     nonce,
						GasTipCap: big.NewInt(2 * params.GWei),
						GasFeeCap: big.NewInt(200 * params.GWei),
						Gas:       params.TxGas,
						To:        &dp.Addresses.Bob,
						Value:     e2eutils.Ether(2),
					})
					receipt := miner.IncludeTx(t, tx)
					require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
					nonce++
				}
				block := miner.ActL1EndBlock(t)
				require.Len(t, block.Transactions(), 2)
				header := block.Header()
				require.Equal(t, timestamp, header.Time)
				require.Equal(t, &types.EmptyRequestsHash, header.RequestsHash)
				if slot*L1SlotTime >= uint64(offset) {
					require.Equal(t, &slot, header.SlotNumber)
					require.NotNil(t, block.AccessList())
					hash := block.AccessList().Hash()
					require.Equal(t, &hash, header.BlockAccessListHash)
				} else {
					require.Nil(t, header.SlotNumber)
					require.Nil(t, header.BlockAccessListHash)
					require.Nil(t, block.AccessList())
				}

				// The replica re-executes each block and validates the state and access list.
				replica.ActL1Sync(miner.CanonL1Chain())(t)
				require.Equal(t, block.Hash(), replica.L1Chain().CurrentHeader().Hash())
			}
		})
	}
}
