package rpcserver

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type decisionLoginTransport struct {
	calls atomic.Int32
}

func (tr *decisionLoginTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.calls.Add(1)
	_ = req.Body.Close()
	status, body := http.StatusUnauthorized, ""
	if req.Header.Get("Authorization") == "Bearer test-token" {
		status = http.StatusOK
		body = `{"success":true,"result":{"answers":{"check":{"type":"noul","noul":1}}}}`
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func stubDecisionLogin(t *testing.T) *decisionLoginTransport {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	tr := &decisionLoginTransport{}
	http.DefaultTransport = tr
	return tr
}

func TestDecisionKeyLoginRejectsCandidateBeforeSaving(t *testing.T) {
	tr := stubDecisionLogin(t)
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	for vendor := range decide.Vendors() {
		if !vendor.DecisionsOnly {
			continue
		}
		before := readAuthFile(t, r.home)
		calls := tr.calls.Load()
		tx := startAPIKeyLogin(t, c, vendor.ID)
		got := submitAPIKeyLogin(t, c, tx.TransactionID, "0123456789abcdef0123456789abcdef:rejected")
		if got.State != rpc.AuthStateFailed || !strings.Contains(got.Error, "/login "+vendor.ID) || !strings.Contains(got.Error, "rejected") {
			t.Errorf("%s: expected rejection and recovery, got %+v", vendor.ID, got)
		}
		if tr.calls.Load() != calls+1 || !bytes.Equal(before, readAuthFile(t, r.home)) {
			t.Errorf("%s: %d checks or stored credentials changed", vendor.ID, tr.calls.Load()-calls)
		}
	}
}
