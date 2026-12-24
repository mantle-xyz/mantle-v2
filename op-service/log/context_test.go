package log

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"github.com/ethereum-optimism/optimism/op-service/log/logfilter"
	"github.com/ethereum-optimism/optimism/op-service/logmods"
)

func TestWithContext(t *testing.T) {
	var buf bytes.Buffer
	h := NewDynamicLogHandler(slog.LevelInfo, slog.NewTextHandler(&buf, nil))
	parent := log.NewLogger(logfilter.WrapContextHandler(h))
	scope := func(value string) context.Context {
		return logfilter.AddLogAttrToContext(context.Background(), "scope", value)
	}
	base := WithContext(parent, scope("base")).With("node", "L2")
	child := WithContext(base, scope("child"))
	_, found := logmods.FindHandler[LvlSetter](child.Handler())
	require.True(t, found)
	child.Info("test")
	require.Contains(t, buf.String(), "node=L2")
	require.Contains(t, buf.String(), "scope=child")
	require.NotContains(t, buf.String(), "scope=base")
	buf.Reset()
	base.Info("test")
	require.Contains(t, buf.String(), "scope=base")
	buf.Reset()
	parent.Info("test")
	require.NotContains(t, buf.String(), "scope=")
	buf.Reset()
	slog.New(child.Handler()).WithGroup("group").InfoContext(scope("explicit"), "test")
	require.Contains(t, buf.String(), "scope=explicit")
}
