package derive

import (
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

// Pin the complete, ordered Mantle upgrade transactions produced with
// mantle-xyz/op-geth v1.6.4. A change to any encoded field changes the hash.
func TestMantleUpgradeDepositHashes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		build  func() ([]hexutil.Bytes, error)
		hashes []string
	}{
		{"Skadi", MantleSkadiNetworkUpgradeTransactions, []string{
			"0x3396dcb41496af7b841961c102561246a6efe5dd65de845684cbfea4195745e7",
			"0x15bbd089fce9ec42168950b21c2f4dc72941a24a0407c0cb48e3dca9ca5abb4f",
		}},
		{"Arsia", MantleArsiaNetworkUpgradeTransactions, []string{
			"0x4db12a24187bbfa634606346e0bbbfa8e334541f5f646fafea9c105abce5a330",
			"0x62c9052307e71785b60ff6c7ff9dc3ee050ca424a021d0f17138feaa9f35d297",
			"0x625264d0789831aa59d33867b80de8b2ada3abb5a66d188d7f64361aab857497",
			"0xf866c5df4190802cefdfab10c3994e1eb679c54b6ad6b85908a453fe2629e027",
			"0xfc25206ec38d46d77b697869ae85db035f56a2d256d5f7a969ff8d696b7bcd82",
			"0x6c73d3330b8ed907f218c4cdbdcf11b24cfc9a168c2ce9f78fc089248bde3ff0",
			"0x82509c8aa2ecd939805fd64b60047dce181c86de851e3f16ee008d5c71933e01",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			txs, err := tc.build()
			require.NoError(t, err)
			require.Len(t, txs, len(tc.hashes))
			for i, tx := range txs {
				require.Equal(t, tc.hashes[i], crypto.Keccak256Hash(tx).Hex(), "transaction %d", i)
			}
		})
	}
}
