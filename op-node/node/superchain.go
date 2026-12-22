package node

import (
	"context"
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/log"

	opparams "github.com/ethereum-optimism/optimism/op-core/params"
	"github.com/ethereum-optimism/optimism/op-node/rollup"
)

var errNodeHalt = errors.New("opted to halt, unprepared for protocol change")

func (n *OpNode) handleProtocolVersionsUpdate(ctx context.Context) error {
	recommended := n.runCfg.RecommendedProtocolVersion()
	required := n.runCfg.RequiredProtocolVersion()
	// if the protocol version sources are disabled we do not process them
	if recommended == (opparams.ProtocolVersion{}) && required == (opparams.ProtocolVersion{}) {
		return nil
	}
	local := rollup.OPStackSupport
	// forward to execution engine, and get back the protocol version that it supports
	engineSupport, err := n.l2Source.SignalSuperchainV1(ctx, recommended, required)
	if err != nil {
		n.log.Warn("failed to notify engine of protocol version", "err", err)
		// engineSupport may still be available, or otherwise zero to signal as unknown
	} else {
		logProtocolVersionSupport(n.log.New("node", "op-node"), engineSupport, recommended, "recommended")
		logProtocolVersionSupport(n.log.New("node", "op-node"), engineSupport, required, "required")
	}
	n.metrics.ReportProtocolVersions(local, engineSupport, recommended, required)
	logProtocolVersionSupport(n.log.New("node", "engine"), local, recommended, "recommended")
	logProtocolVersionSupport(n.log.New("node", "engine"), local, required, "required")

	// We may need to halt the node, if the user opted in to handling incompatible protocol-version signals
	return n.haltMaybe()
}

// haltMaybe returns errNodeHalt if the runtime config indicates an incompatible required protocol change
// and the node is configured to opt-in to halting at this protocol-change level.
func (n *OpNode) haltMaybe() error {
	local := rollup.OPStackSupport
	required := n.runCfg.RequiredProtocolVersion()
	if haltMaybe(n.rollupHalt, local.Compare(required)) { // halt if we opted in to do so at this granularity
		n.log.Error("Opted to halt, unprepared for protocol change", "required", required, "local", local)
		// Avoid deadlocking the runtime config reloader by closing the OpNode elsewhere
		return errNodeHalt
	}
	return nil
}

// haltMaybe returns true when we should halt, given the halt-option and required-version comparison
func haltMaybe(haltOption string, reqCmp opparams.ProtocolVersionComparison) bool {
	var needLevel int
	switch haltOption {
	case "major":
		needLevel = 3
	case "minor":
		needLevel = 2
	case "patch":
		needLevel = 1
	default:
		return false // do not consider halting if not configured to
	}
	haveLevel := 0
	switch reqCmp {
	case opparams.OutdatedMajor:
		haveLevel = 3
	case opparams.OutdatedMinor:
		haveLevel = 2
	case opparams.OutdatedPatch:
		haveLevel = 1
	}
	return haveLevel >= needLevel
}

func logProtocolVersionSupport(logger log.Logger, local, other opparams.ProtocolVersion, name string) {
	switch local.Compare(other) {
	case opparams.AheadMajor:
		logger.Info(fmt.Sprintf("Ahead with major %s protocol version change", name))
	case opparams.AheadMinor, opparams.AheadPatch, opparams.AheadPrerelease:
		logger.Debug(fmt.Sprintf("Ahead with compatible %s protocol version change", name))
	case opparams.Matching:
		logger.Debug(fmt.Sprintf("Latest %s protocol version is supported", name))
	case opparams.OutdatedMajor:
		logger.Error(fmt.Sprintf("Outdated with major %s protocol change", name))
	case opparams.OutdatedMinor:
		logger.Warn(fmt.Sprintf("Outdated with minor backward-compatible %s protocol change", name))
	case opparams.OutdatedPatch:
		logger.Info(fmt.Sprintf("Outdated with support backward-compatible %s protocol change", name))
	case opparams.OutdatedPrerelease:
		logger.Debug(fmt.Sprintf("New %s protocol pre-release is available", name))
	case opparams.DiffBuild:
		logger.Debug(fmt.Sprintf("Ignoring %s protocolversion signal, local build is different", name))
	case opparams.DiffVersionType:
		logger.Warn(fmt.Sprintf("Failed to recognize %s protocol version signal version-type", name))
	case opparams.EmptyVersion:
		logger.Debug(fmt.Sprintf("No %s protocol version available to check", name))
	case opparams.InvalidVersion:
		logger.Warn(fmt.Sprintf("Invalid protocol version comparison with %s", name))
	}
}
