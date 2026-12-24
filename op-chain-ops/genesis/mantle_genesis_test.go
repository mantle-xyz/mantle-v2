package genesis

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-chain-ops/foundry"
	"github.com/ethereum-optimism/optimism/op-core/forks"
	opgenesis "github.com/ethereum-optimism/optimism/op-core/genesis"
	"github.com/ethereum-optimism/optimism/op-core/predeploys"
	"github.com/ethereum-optimism/optimism/op-service/eth"
)

// Reference hashes captured from the unmodified builder at 9bb96f4d4
// with mantle-xyz/op-geth v1.6.4 and the synthetic allocation below.
func TestMantleGenesisForks(t *testing.T) {
	const before = "0x063e4a5a18dc8e02ebb45221be6ebd065bf975ffca86d939cbfbacd183f34c72"
	const skadi = "0x635d3c3014558b68a31090f0e2bfeec45d16e84076134ddc95e6d400234d40d3"
	const arsia = "0x425d8af5a8aae4567ac596063b57095f5a2c80ed51490729104d7c78376c4227"
	start := &eth.BlockRef{Time: 12345678, Number: 123, Hash: common.Hash{1}}
	alloc := &foundry.ForgeAllocs{Accounts: make(types.GenesisAlloc)}
	for i := 0; i < 2048; i++ {
		addr := common.BigToAddress(new(big.Int).Or(l2PredeployNamespace.Big(), big.NewInt(int64(i))))
		alloc.Accounts[addr] = types.Account{Balance: new(big.Int), Code: []byte{0x60, 0}}
	}
	addr := predeploys.L2ToL1MessagePasserAddr
	account := alloc.Accounts[addr]
	account.Storage = map[common.Hash]common.Hash{{1}: {2}, {3}: {4}, {5}: {}}
	alloc.Accounts[addr] = account
	for _, tc := range []struct {
		name      string
		configure func(*DeployConfig)
		wantHash  string
	}{
		{"before Skadi", func(c *DeployConfig) { c.ActivateMantleForkAtOffset(forks.MantleSkadi, 20) }, before},
		{"Skadi", func(c *DeployConfig) { c.ActivateMantleForkAtOffset(forks.MantleSkadi, 0) }, skadi},
		{"Limb", func(c *DeployConfig) { c.ActivateMantleForkAtOffset(forks.MantleLimb, 0) }, skadi},
		{"Arsia", func(c *DeployConfig) { c.ActivateMantleForkAtOffset(forks.MantleArsia, 0) }, arsia},
		{"Elysium", func(c *DeployConfig) { c.ActivateMantleForkAtOffset(forks.MantleElysium, 0) }, arsia},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := new(DeployConfig)
			cfg.L2ChainID = 777
			cfg.L1ChainID = 1
			cfg.OptimismPortalProxy = common.Address{1}
			cfg.SystemConfigProxy = common.Address{2}
			cfg.L2GenesisBlockGasLimit = 30000000
			cfg.L2BlockTime = 2
			tc.configure(cfg)
			g, err := BuildMantleGenesis(cfg, alloc, start)
			require.NoError(t, err)
			block := g.ToBlock()
			require.Equal(t, common.HexToHash(tc.wantHash), block.Hash())
			if tc.wantHash == before {
				require.Nil(t, block.Header().WithdrawalsHash)
			} else {
				require.Equal(t, common.HexToHash("0xc14a972ff37a31d58badf880928348d5ce3fa02d50a3d935686d937d6b68b071"), *block.Header().WithdrawalsHash)
			}
			data, err := json.Marshal(g)
			require.NoError(t, err)
			var restored opgenesis.Genesis
			require.NoError(t, json.Unmarshal(data, &restored))
			require.Equal(t, g.Config, restored.Config)
			require.Equal(t, block.Hash(), restored.ToBlock().Hash())
			rollup, err := cfg.MantleRollupConfig(start, block.Hash(), block.NumberU64())
			require.NoError(t, err)
			require.Equal(t, block.Hash(), rollup.Genesis.L2.Hash)
			require.Equal(t, rollup.MantleSkadiTime, g.Config.PragueTime)
			require.Equal(t, rollup.MantleLimbTime, g.Config.OsakaTime)
			require.Equal(t, rollup.MantleArsiaTime, g.Config.IsthmusTime)
			require.Equal(t, rollup.MantleElysiumTime, g.Config.MantleElysiumTime)
		})
	}
}
