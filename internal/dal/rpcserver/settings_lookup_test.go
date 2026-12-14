package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	model "github.com/gosuda/dalgona/llm"
)

type settingsLister struct {
	listingProvider
	lookup func(context.Context) ([]model.Model, error)
}

func (p settingsLister) Models(ctx context.Context) ([]model.Model, error) {
	return p.lookup(ctx)
}

func settingsLookupServer(t *testing.T, provider settingsLister, others ...string) (*server, string) {
	t.Helper()
	r := newRig(t, config.ApprovalAuto)
	registry := model.NewRegistry()
	if err := registry.Register("openai", provider); err != nil {
		t.Fatal(err)
	}
	for _, id := range others {
		if err := registry.Register(id, listingProvider{models: []model.Model{{ID: "gpt-test"}}}); err != nil {
			t.Fatal(err)
		}
	}
	r.cfg.ProviderIDs = append(r.cfg.ProviderIDs, others...)
	r.cfg.Providers = func(agent.RetryFunc) (*model.Registry, error) { return registry, nil }
	r.openHost()
	if err := r.host.WriteSettings(config.SettingEdit{Key: "theme", Value: "night"}); err != nil {
		t.Fatal(err)
	}
	return &server{host: r.host, log: r.cfg.Logger}, filepath.Join(r.home, "settings.toml")
}

const settingsBatch = `{"edits":[{"keyPath":"verbosity","value":"low","mergeStrategy":"replace"},{"keyPath":"reasoning","value":"xhigh","mergeStrategy":"replace"}]}`

func TestBatchCannotCommitWithoutEffortValidation(t *testing.T) {
	unavailable := errors.New("catalog offline")
	for _, tc := range []struct {
		name    string
		level   string
		failure error
		others  []string
		want    int
	}{
		{"allowed", "xhigh", nil, nil, 0},
		{"unsupported", "high", nil, nil, rpc.CodeInvalidParams},
		{"partial", "", unavailable, []string{"other"}, -32010},
		{"failed", "", unavailable, nil, -32010},
		{"cancelled", "", context.Canceled, nil, -32019},
		{"cancelled with supported model", "xhigh", context.Canceled, nil, -32019},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s, path := settingsLookupServer(t, settingsLister{lookup: func(context.Context) ([]model.Model, error) {
				if errors.Is(tc.failure, context.Canceled) {
					cancel()
				}
				if tc.level != "" {
					return []model.Model{{ID: "gpt-test", Efforts: []string{tc.level}}}, nil
				}
				return nil, tc.failure
			}}, tc.others...)
			checkBatchOutcome(t, ctx, s, path, tc.want)
		})
	}
}

func checkBatchOutcome(t *testing.T, ctx context.Context, s *server, path string, want int) {
	t.Helper()
	before := fileVersion(t, path)
	_, err := s.configBatchWrite(ctx, jsontext.Value(settingsBatch))
	if changed := fileVersion(t, path) != before; changed != (want == 0) {
		t.Errorf("settings changed = %t, expected code %d, got %v", changed, want, err)
	}
	if want == 0 && err == nil {
		return
	}
	if coded, ok := errors.AsType[*rpc.RPCError](err); !ok || coded.Code != want {
		t.Fatalf("batch error = %v, want code %d", err, want)
	}
}

func TestCancelledAutoEffortCannotBypassCommitCheck(t *testing.T) {
	s, path := settingsLookupServer(t, settingsLister{lookup: func(context.Context) ([]model.Model, error) {
		t.Fatal("auto must not query the catalog")
		return nil, nil
	}})
	before := fileVersion(t, path)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.configValueWrite(ctx, jsontext.Value(`{"keyPath":"reasoning","value":"auto"}`))
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorCancelled || fileVersion(t, path) != before {
		t.Fatalf("cancelled auto write: %v, file unchanged = %t", err, fileVersion(t, path) == before)
	}
}

func TestCancelRequestDuringSettingsLookupPreventsCommit(t *testing.T) {
	started := make(chan struct{})
	s, path := settingsLookupServer(t, settingsLister{lookup: func(ctx context.Context) ([]model.Model, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	before := fileVersion(t, path)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	left, right := net.Pipe()
	conn := rpc.NewConn(ctx, left, func(ctx context.Context, _ string, params jsontext.Value) (jsontext.Value, error) {
		return s.configBatchWrite(ctx, params)
	})
	conn.OpenStream("s1", nil)
	t.Cleanup(func() { _ = conn.Close(); _ = right.Close() })
	if _, err := io.WriteString(right, `{"jsonrpc":"2.0","id":"page-1","method":"config/batchWrite","params":`+settingsBatch+"}\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := io.WriteString(right, `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":"page-1"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := right.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	checkCancelReply(t, right)
	if ctx.Err() != nil || fileVersion(t, path) != before {
		t.Fatal("request cancellation did not stop the batch before persistence")
	}
}
