// Command gen-vectors produces reference data from Mantle's Go op-node / op-batcher code, used by
// the Rust batcher's parity tests.
//
//	go run ./rust/batcher/tools/gen-vectors vectors       # blob encoding vectors (JSON on stdout)
//	go run ./rust/batcher/tools/gen-vectors decode <dir>  # Go derivation of Rust-encoded blobs
//
// Blob vectors: for each length n, data[i] = (i*131 + n*7 + 13) % 251 — the same formula the Rust
// test uses — is encoded with op-service/eth.Blob.FromData, the encoder the Go op-batcher uses
// (op-batcher/batcher/tx_data.go Blobs()), and the keccak256 of the 131072-byte blob is recorded.
//
// Decode: see decode below.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/ethereum/go-ethereum/log"
	"github.com/holiman/uint256"

	"github.com/ethereum-optimism/optimism/op-node/rollup"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-service/eth"
	"github.com/ethereum-optimism/optimism/op-service/testutils"
)

type blobVector struct {
	Len      int    `json:"len"`
	BlobHash string `json:"blob_keccak256"`
}

func patterned(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte((i*131 + n*7 + 13) % 251)
	}
	return data
}

func vectors() {
	lengths := []int{0, 1, 27, 31, 32, 127, 128, 1000, 130043, eth.MaxBlobDataSize}
	out := make([]blobVector, 0, len(lengths))
	for _, n := range lengths {
		var b eth.Blob
		if err := b.FromData(patterned(n)); err != nil {
			panic(fmt.Sprintf("len %d: %v", n, err))
		}
		out = append(out, blobVector{Len: n, BlobHash: crypto.Keccak256Hash(b[:]).Hex()})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", " ")
	if err := enc.Encode(out); err != nil {
		panic(err)
	}
}

// l1Txs serves each fake L1 block's transactions. The embedded mock supplies the rest of
// derive.L1Fetcher, which the data sources never call.
type l1Txs struct {
	testutils.MockL1Source
	txs map[common.Hash]types.Transactions
}

func (f *l1Txs) InfoAndTxsByHash(_ context.Context, hash common.Hash) (eth.BlockInfo, types.Transactions, error) {
	return nil, f.txs[hash], nil
}

// l1Blobs serves each fake L1 block's blobs by their index in the block.
type l1Blobs struct {
	blobs map[common.Hash][]*eth.Blob
}

func (f *l1Blobs) GetBlobs(_ context.Context, ref eth.L1BlockRef, hashes []eth.IndexedBlobHash) ([]*eth.Blob, error) {
	out := make([]*eth.Blob, 0, len(hashes))
	for _, h := range hashes {
		out = append(out, f.blobs[ref.Hash][h.Index])
	}
	return out, nil
}

type batchJSON struct {
	Channel    int         `json:"channel"`
	ParentHash common.Hash `json:"parent_hash"`
	EpochNum   uint64      `json:"epoch_num"`
	EpochHash  common.Hash `json:"epoch_hash"`
	Timestamp  uint64      `json:"timestamp"`
	Txs        []string    `json:"txs"`
}

// decode derives the batches in dir the way Mantle's Go op-node does, and prints one JSON line
// per singular batch.
//
// dir holds raw 131072-byte blobs written by the Rust test, named KKKK_TTTT_BB.blob: blob BB of
// batcher transaction TTTT, included in L1 block KKKK; all three in submission order. A calldata
// batcher transaction is a file KKKK_TTTT.calldata holding its calldata (version byte and
// frame). Each transaction is signed by a fixed key, and a block holds its transactions in order
// with the blobs of its blob transactions indexed consecutively, as on L1. Every block is opened through one
// derive.DataSourceFactory configured with Ecotone, Everest and Arsia at genesis, as on the
// proof-of-concept chain, so the first block goes through MantleBlobDataSource (for each
// transaction, Mantle's RLP format over the joined blobs is attempted, then the per-blob fallback,
// which switches the factory over) and later blocks through the standard BlobDataSource. Frames
// go through derive.ParseFrames and an in-order derive.Channel (Holocene), and channel data
// through derive.BatchReader with Fjord (Brotli) enabled. Any error panics: the Rust test treats
// a failed run as a mismatch. GEN_VECTORS_DEBUG=1 logs the data sources' debug output to stderr.
func decode(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		panic(err)
	}
	// block -> transaction -> blob files, or the one calldata file. File names sort in
	// submission order.
	blocks := map[int]map[int][]string{}
	calldata := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		ext := filepath.Ext(name)
		if ext != ".blob" && ext != ".calldata" {
			continue
		}
		parts := strings.Split(strings.TrimSuffix(name, ext), "_")
		if (ext == ".blob" && len(parts) != 3) || (ext == ".calldata" && len(parts) != 2) {
			panic("bad batcher data file name " + name)
		}
		if ext == ".calldata" {
			calldata[filepath.Join(dir, name)] = true
		}
		blockIdx, err := strconv.Atoi(parts[0])
		if err != nil {
			panic(err)
		}
		txIdx, err := strconv.Atoi(parts[1])
		if err != nil {
			panic(err)
		}
		if blocks[blockIdx] == nil {
			blocks[blockIdx] = map[int][]string{}
		}
		blocks[blockIdx][txIdx] = append(blocks[blockIdx][txIdx], filepath.Join(dir, name))
	}
	if len(blocks) == 0 {
		panic("no blobs in " + dir)
	}

	key, err := crypto.ToECDSA(common.FromHex("0x0101010101010101010101010101010101010101010101010101010101010101"))
	if err != nil {
		panic(err)
	}
	batcherAddr := crypto.PubkeyToAddress(key.PublicKey)
	zero := uint64(0)
	cfg := &rollup.Config{
		L1ChainID:         big.NewInt(900),
		BatchInboxAddress: common.HexToAddress("0xff00000000000000000000000000000000000000"),
		EcotoneTime:       &zero,
		MantleEverestTime: &zero,
		MantleArsiaTime:   &zero,
	}
	signer := cfg.L1Signer()
	txs := &l1Txs{txs: map[common.Hash]types.Transactions{}}
	blobsSrc := &l1Blobs{blobs: map[common.Hash][]*eth.Blob{}}
	logger := log.NewLogger(log.DiscardHandler())
	if os.Getenv("GEN_VECTORS_DEBUG") != "" {
		logger = log.NewLogger(log.NewTerminalHandlerWithLevel(os.Stderr, log.LevelDebug, false))
	}
	factory := derive.NewDataSourceFactory(logger, cfg, txs, blobsSrc, nil)

	blockIdxs := sortedKeys(blocks)

	ctx := context.Background()
	channels := map[derive.ChannelID]*derive.Channel{}
	channelCount := 0
	enc := json.NewEncoder(os.Stdout)
	nonce := uint64(0)
	for n, blockIdx := range blockIdxs {
		ref := eth.L1BlockRef{
			Hash:   crypto.Keccak256Hash([]byte(fmt.Sprintf("l1 block %d", n))),
			Number: uint64(n + 1),
			Time:   uint64(n+1) * 12,
		}
		var blockTxs types.Transactions
		var blockBlobs []*eth.Blob
		for _, txIdx := range sortedKeys(blocks[blockIdx]) {
			files := blocks[blockIdx][txIdx]
			sort.Strings(files)
			if len(files) == 1 && calldata[files[0]] {
				data, err := os.ReadFile(files[0])
				if err != nil {
					panic(err)
				}
				to := cfg.BatchInboxAddress
				blockTxs = append(blockTxs, types.MustSignNewTx(key, signer, &types.DynamicFeeTx{
					ChainID:   cfg.L1ChainID,
					Nonce:     nonce,
					Gas:       10_000_000,
					GasFeeCap: big.NewInt(1),
					To:        &to,
					Data:      data,
				}))
				nonce++
				continue
			}
			var hashes []common.Hash
			for _, f := range files {
				raw, err := os.ReadFile(f)
				if err != nil {
					panic(err)
				}
				if len(raw) != eth.BlobSize {
					panic(fmt.Sprintf("%s is %d bytes, not a blob", f, len(raw)))
				}
				var b eth.Blob
				copy(b[:], raw)
				commitment, err := kzg4844.BlobToCommitment(b.KZGBlob())
				if err != nil {
					panic(err)
				}
				blockBlobs = append(blockBlobs, &b)
				hashes = append(hashes, kzg4844.CalcBlobHashV1(sha256.New(), &commitment))
			}
			blockTxs = append(blockTxs, types.MustSignNewTx(key, signer, &types.BlobTx{
				ChainID:    uint256.MustFromBig(cfg.L1ChainID),
				Nonce:      nonce,
				Gas:        21_000,
				GasFeeCap:  uint256.NewInt(1),
				BlobFeeCap: uint256.NewInt(1),
				To:         cfg.BatchInboxAddress,
				BlobHashes: hashes,
			}))
			nonce++
		}
		txs.txs[ref.Hash] = blockTxs
		blobsSrc.blobs[ref.Hash] = blockBlobs
		fmt.Fprintf(os.Stderr, "l1 block %d: %d batcher txs (%d calldata), %d blobs\n", n+1, len(blockTxs), countCalldata(blockTxs), len(blockBlobs))

		src, err := factory.OpenData(ctx, ref, batcherAddr)
		if err != nil {
			panic(err)
		}
		for {
			data, err := src.Next(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				panic(fmt.Sprintf("l1 block %d: %v", n+1, err))
			}
			frames, err := derive.ParseFrames(data)
			if err != nil {
				panic(fmt.Sprintf("l1 block %d: %v", n+1, err))
			}
			for _, frame := range frames {
				ch, ok := channels[frame.ID]
				if !ok {
					if frame.FrameNumber != 0 {
						panic(fmt.Sprintf("channel %x starts at frame %d", frame.ID, frame.FrameNumber))
					}
					ch = derive.NewChannel(frame.ID, ref, true)
					channels[frame.ID] = ch
				}
				if err := ch.AddFrame(frame, ref); err != nil {
					panic(err)
				}
				if !ch.IsReady() {
					continue
				}
				next, err := derive.BatchReader(ch.Reader(), 100_000_000, true)
				if err != nil {
					panic(err)
				}
				for {
					bd, err := next()
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						panic(fmt.Sprintf("channel %x: %v", frame.ID, err))
					}
					sb, err := derive.GetSingularBatch(bd)
					if err != nil {
						panic(err)
					}
					out := batchJSON{
						Channel:    channelCount,
						ParentHash: sb.ParentHash,
						EpochNum:   uint64(sb.EpochNum),
						EpochHash:  sb.EpochHash,
						Timestamp:  sb.Timestamp,
						Txs:        make([]string, 0, len(sb.Transactions)),
					}
					for _, t := range sb.Transactions {
						out.Txs = append(out.Txs, t.String())
					}
					if err := enc.Encode(out); err != nil {
						panic(err)
					}
				}
				delete(channels, frame.ID)
				channelCount++
			}
		}
	}
	if len(channels) != 0 {
		panic(fmt.Sprintf("%d channels never completed", len(channels)))
	}
}

func countCalldata(txs types.Transactions) int {
	n := 0
	for _, tx := range txs {
		if tx.Type() != types.BlobTxType {
			n++
		}
	}
	return n
}

func sortedKeys[V any](m map[int]V) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: gen-vectors vectors | decode <dir>")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "vectors":
		vectors()
	case "decode":
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: gen-vectors decode <dir>")
			os.Exit(2)
		}
		decode(os.Args[2])
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		os.Exit(2)
	}
}
