package herdr

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
)

type Product string

const (
	Dal     Product = "dal"
	Dalgona Product = "dalgona"
)

const callLimit = 5 * time.Second

var processSequence = &sequence{now: time.Now}

type setup struct {
	product Product
	panes   bool
	getenv  func(string) string
	run     runner
	seq     *sequence
	limit   time.Duration
	logf    func(string, ...any)
}

func Wrap(product Product, subagentPanes bool, backend app.TUIBackend) app.TUIBackend {
	return wrap(backend, setup{
		product: product, panes: product == Dalgona && subagentPanes, getenv: os.Getenv, run: execute,
		seq: processSequence, limit: callLimit, logf: slog.Error,
	})
}

func wrap(backend app.TUIBackend, s setup) app.TUIBackend {
	return func(ctx context.Context, opts app.TUIOptions) error {
		r := s.reporter()
		if r == nil {
			return backend(ctx, opts)
		}
		w := startWorker(ctx, r, s.limit)
		defer w.close(context.WithoutCancel(ctx))
		return backend(ctx, w.attach(opts, s.panes))
	}
}

func (s setup) reporter() *reporter {
	pane, binary := s.getenv("HERDR_PANE_ID"), s.getenv("HERDR_BIN_PATH")
	if s.getenv("HERDR_ENV") != "1" || pane == "" || binary == "" || s.getenv("HERDR_SOCKET_PATH") == "" {
		return nil
	}
	return &reporter{product: s.product, pane: pane, binary: binary, run: s.run, seq: s.seq, logf: s.logf}
}
