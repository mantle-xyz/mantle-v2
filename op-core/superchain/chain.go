// Package superchain reads the registry format used by mantle-xyz/op-geth
// v1.6.4. The pinned network data lives in the bundle subpackage.
package superchain

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"sort"
	"strconv"
	"sync"

	"github.com/BurntSushi/toml"
	"github.com/klauspost/compress/zstd"
)

var ErrUnknownChain = errors.New("unknown chain")

// ChainConfigLoader reads chain metadata eagerly and decodes TOML and genesis on demand.
type ChainConfigLoader struct {
	configDataReader     fs.FS
	Chains               map[uint64]*Chain
	idsByName            map[string]uint64
	superchainsByNetwork map[string]Superchain
	mtx                  sync.Mutex
}

func NewChainConfigLoader(configData []byte) (*ChainConfigLoader, error) {
	configDataReader, err := zip.NewReader(bytes.NewReader(configData), int64(len(configData)))
	if err != nil {
		return nil, fmt.Errorf("opening zip reader: %w", err)
	}
	dictR, err := configDataReader.Open("dictionary")
	if err != nil {
		return nil, fmt.Errorf("error opening dictionary: %w", err)
	}
	defer dictR.Close()
	genesisZstdDict, err := io.ReadAll(dictR)
	if err != nil {
		return nil, fmt.Errorf("error reading dictionary: %w", err)
	}
	chainFile, err := configDataReader.Open("chains.json")
	if err != nil {
		return nil, fmt.Errorf("error opening chains file: %w", err)
	}
	defer chainFile.Close()
	chains := make(map[uint64]*Chain)
	if err := json.NewDecoder(chainFile).Decode(&chains); err != nil {
		return nil, fmt.Errorf("error decoding chains file: %w", err)
	}
	idsByName := make(map[string]uint64, len(chains))
	for chainID, chain := range chains {
		if chain == nil || chain.Name == "" || chain.Network == "" {
			return nil, fmt.Errorf("invalid registry entry for chain %d", chainID)
		}
		name := chain.Name + "-" + chain.Network
		if _, ok := idsByName[name]; ok {
			return nil, fmt.Errorf("duplicate network name %q", name)
		}
		idsByName[name] = chainID
		chain.configDataReader = configDataReader
		chain.genesisZstdDict = genesisZstdDict
	}
	return &ChainConfigLoader{
		superchainsByNetwork: make(map[string]Superchain),
		configDataReader:     configDataReader,
		Chains:               chains,
		idsByName:            idsByName,
	}, nil
}

func (c *ChainConfigLoader) ChainIDByName(name string) (uint64, error) {
	id, ok := c.idsByName[name]
	if !ok {
		return 0, fmt.Errorf("%w %q", ErrUnknownChain, name)
	}
	return id, nil
}

func (c *ChainConfigLoader) ChainNames() []string {
	var out []string
	for _, ch := range c.Chains {
		out = append(out, ch.Name+"-"+ch.Network)
	}
	sort.Strings(out)
	return out
}

// GetDepset defaults to the chain itself when the registry declares no
// interop configuration. Never modify the cached chain config.
func (c *ChainConfigLoader) GetDepset(chainID uint64) (map[string]Dependency, error) {
	chain, err := c.GetChain(chainID)
	if err != nil {
		return nil, err
	}
	cfg, err := chain.Config()
	if err != nil {
		return nil, err
	}
	if cfg.Interop == nil {
		return map[string]Dependency{strconv.FormatUint(cfg.ChainID, 10): {}}, nil
	}
	return maps.Clone(cfg.Interop.Dependencies), nil
}

func (c *ChainConfigLoader) GetChain(chainID uint64) (*Chain, error) {
	chain, ok := c.Chains[chainID]
	if !ok {
		return nil, fmt.Errorf("%w ID: %d", ErrUnknownChain, chainID)
	}
	return chain, nil
}

type Chain struct {
	Name    string `json:"name"`
	Network string `json:"network"`

	configDataReader fs.FS
	genesisZstdDict  []byte

	config  *ChainConfig
	genesis []byte

	// Loading the genesis is expensive and independent of reading the config.
	configOnce            sync.Once
	genesisOnce           sync.Once
	configErr, genesisErr error
}

func (c *Chain) Config() (*ChainConfig, error) {
	c.configOnce.Do(c.populateConfig)
	return c.config, c.configErr
}

func (c *Chain) GenesisData() ([]byte, error) {
	c.genesisOnce.Do(c.populateGenesis)
	return c.genesis, c.genesisErr
}

func (c *Chain) populateConfig() {
	configFile, err := c.configDataReader.Open(path.Join("configs", c.Network, c.Name+".toml"))
	if err != nil {
		c.configErr = fmt.Errorf("error opening chain config file %s/%s: %w", c.Network, c.Name, err)
		return
	}
	defer configFile.Close()

	var cfg ChainConfig
	if _, err := toml.NewDecoder(configFile).Decode(&cfg); err != nil {
		c.configErr = fmt.Errorf("error decoding chain config file %s/%s: %w", c.Network, c.Name, err)
		return
	}
	c.config = &cfg
}

func (c *Chain) populateGenesis() {
	genesisFile, err := c.configDataReader.Open(path.Join("genesis", c.Network, c.Name+".json.zst"))
	if err != nil {
		c.genesisErr = fmt.Errorf("error opening compressed genesis file %s/%s: %w", c.Network, c.Name, err)
		return
	}
	defer genesisFile.Close()
	zstdR, err := zstd.NewReader(genesisFile, zstd.WithDecoderDicts(c.genesisZstdDict))
	if err != nil {
		c.genesisErr = fmt.Errorf("error creating zstd reader for %s/%s: %w", c.Network, c.Name, err)
		return
	}
	defer zstdR.Close()

	out, err := io.ReadAll(zstdR)
	if err != nil {
		c.genesisErr = fmt.Errorf("error reading genesis file for %s/%s: %w", c.Network, c.Name, err)
		return
	}
	c.genesis = out
}
