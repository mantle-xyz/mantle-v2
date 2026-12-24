package log

import (
	"context"
	"log/slog"

	"github.com/ethereum/go-ethereum/log"
)

// WithContext binds the logger to a component or test scope without changing
// the parent logger. Rebinding replaces the previous default context.
func WithContext(l log.Logger, ctx context.Context) log.Logger {
	// Let loggers with extra behavior (e.g. test output flushing) bind
	// their inner logger while retaining the wrapper.
	if wrapper, ok := l.(interface {
		WithLogContext(context.Context) log.Logger
	}); ok {
		return wrapper.WithLogContext(ctx)
	}
	h := l.Handler()
	if bound, ok := h.(*boundHandler); ok {
		h = bound.inner
	}
	return log.NewLogger(&boundHandler{inner: h, ctx: ctx})
}

type boundHandler struct {
	inner slog.Handler
	ctx   context.Context
}

func (h *boundHandler) Unwrap() slog.Handler { return h.inner }

func (h *boundHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(h.context(ctx), level)
}

func (h *boundHandler) Handle(ctx context.Context, rec slog.Record) error {
	return h.inner.Handle(h.context(ctx), rec)
}

// Geth uses context.Background for calls without a context. Explicit contexts
// passed by slog callers take priority.
func (h *boundHandler) context(ctx context.Context) context.Context {
	if ctx == nil || ctx == context.Background() {
		return h.ctx
	}
	return ctx
}

func (h *boundHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &boundHandler{inner: h.inner.WithAttrs(attrs), ctx: h.ctx}
}

func (h *boundHandler) WithGroup(name string) slog.Handler {
	return &boundHandler{inner: h.inner.WithGroup(name), ctx: h.ctx}
}
