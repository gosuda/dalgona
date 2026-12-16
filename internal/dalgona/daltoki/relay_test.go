package daltoki

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	json "encoding/json/v2"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type fakeIntakeStore struct {
	mu        sync.Mutex
	envelopes []Envelope
	failAfter int
}

func (f *fakeIntakeStore) Admit(ctx context.Context, envelope Envelope) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAfter >= 0 && len(f.envelopes) >= f.failAfter {
		return false, fmt.Errorf("daltoki: intake store unavailable")
	}
	f.envelopes = append(f.envelopes, envelope)
	return true, nil
}

func (f *fakeIntakeStore) admitted() []Envelope {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Envelope(nil), f.envelopes...)
}

type relayHarness struct {
	server *httptest.Server
	failed int
	pulls  int
	acks   []string
	ack    int
	next   *string
	mu     sync.Mutex
}

func (h *relayHarness) servePull(t *testing.T, w http.ResponseWriter, items []Envelope) {
	t.Helper()
	h.mu.Lock()
	h.pulls++
	fail := h.pulls <= h.failed
	nextOverride := h.next
	h.mu.Unlock()
	if fail {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	next := lastDelivery(items)
	if nextOverride != nil {
		next = *nextOverride
	}
	body, err := json.Marshal(RelayPage{Items: items, Next: next})
	if err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func newRelayHarness(t *testing.T, items []Envelope) *relayHarness {
	t.Helper()
	h := &relayHarness{}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/daltoki/relay/pull":
			h.servePull(t, w, items)
		case "/daltoki/relay/ack":
			var decoded struct {
				Through string `json:"through"`
			}
			if err := json.Unmarshal(readBody(t, r), &decoded); err != nil {
				t.Errorf("ack decode: %v", err)
			}
			h.mu.Lock()
			h.acks = append(h.acks, decoded.Through)
			ackStatus := h.ack
			h.mu.Unlock()
			if ackStatus == 0 {
				ackStatus = http.StatusNoContent
			}
			w.WriteHeader(ackStatus)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(h.server.Close)
	return h
}

func lastDelivery(items []Envelope) string {
	if len(items) == 0 {
		return ""
	}
	return items[len(items)-1].DeliveryID
}

const relayFixtureKey = "relay-secret"

func signedEnvelope(secret, id, event string, body []byte, at time.Time) Envelope {
	return Envelope{
		DeliveryID: id,
		Event:      event,
		ReceivedAt: at,
		BodySHA256: BodyDigest(body),
		Signature:  signBody(secret, body)[len("sha256="):],
		Body:       body,
	}
}

func testRelayIntake(t *testing.T, server *httptest.Server, store IntakeStore) *RelayIntake {
	t.Helper()
	client, err := NewRelayClient(server.URL, "relay-token", server.Client())
	if err != nil {
		t.Fatalf("NewRelayClient: %v", err)
	}
	return NewRelayIntake(client, relayFixtureKey, store, time.Now, nil)
}

func TestRelayAckAfterDurability(t *testing.T) {
	now := time.Now()
	items := []Envelope{
		signedEnvelope(relayFixtureKey, "delivery-1", "issues", []byte(`{"action":"opened"}`), now),
		signedEnvelope(relayFixtureKey, "delivery-2", "issue_comment", []byte(`{"action":"created"}`), now),
	}
	harness := newRelayHarness(t, items)
	store := &fakeIntakeStore{failAfter: -1}
	intake := testRelayIntake(t, harness.server, store)

	next, err := intake.PollOnce(context.Background(), "")
	if err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if next != "delivery-2" {
		t.Fatalf("next = %q", next)
	}
	if got := len(store.admitted()); got != 2 {
		t.Fatalf("admitted = %d", got)
	}
	harness.mu.Lock()
	acks := append([]string(nil), harness.acks...)
	harness.mu.Unlock()
	if len(acks) != 1 || acks[0] != "delivery-2" {
		t.Fatalf("acks = %v", acks)
	}
}

func TestRelayAckHoldsUndurableTail(t *testing.T) {
	now := time.Now()
	items := []Envelope{
		signedEnvelope(relayFixtureKey, "delivery-1", "issues", []byte(`{"action":"opened"}`), now),
		signedEnvelope(relayFixtureKey, "delivery-2", "issue_comment", []byte(`{"action":"created"}`), now),
		signedEnvelope(relayFixtureKey, "delivery-3", "issues", []byte(`{"action":"closed"}`), now),
	}
	harness := newRelayHarness(t, items)
	store := &fakeIntakeStore{failAfter: 1}
	intake := testRelayIntake(t, harness.server, store)

	next, err := intake.PollOnce(context.Background(), "")
	if err == nil {
		t.Fatal("expected store error")
	}
	if next != "delivery-1" {
		t.Fatalf("next = %q", next)
	}
	harness.mu.Lock()
	acks := append([]string(nil), harness.acks...)
	harness.mu.Unlock()
	if len(acks) != 1 || acks[0] != "delivery-1" {
		t.Fatalf("acks = %v", acks)
	}
	if got := len(store.admitted()); got != 1 {
		t.Fatalf("admitted = %d", got)
	}
}

func TestRelayRejectsForgedEnvelopeWithoutAck(t *testing.T) {
	now := time.Now()
	forged := signedEnvelope("attacker", "delivery-9", "issues", []byte(`{"action":"opened"}`), now)
	harness := newRelayHarness(t, []Envelope{forged})
	store := &fakeIntakeStore{failAfter: -1}
	intake := testRelayIntake(t, harness.server, store)

	if _, err := intake.PollOnce(context.Background(), ""); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if got := len(store.admitted()); got != 0 {
		t.Fatalf("forged envelope admitted: %d", got)
	}
	harness.mu.Lock()
	acks := append([]string(nil), harness.acks...)
	harness.mu.Unlock()
	if len(acks) != 1 || acks[0] != "delivery-9" {
		t.Fatalf("acks = %v", acks)
	}
}

func TestRelayPollAdmitsMaximumSizeWebhook(t *testing.T) {
	body := bytes.Repeat([]byte("x"), maxWebhookBody)
	envelope := signedEnvelope(relayFixtureKey, "delivery-max", "issues", body, time.Now())
	harness := newRelayHarness(t, []Envelope{envelope})
	store := &fakeIntakeStore{failAfter: -1}
	intake := testRelayIntake(t, harness.server, store)

	if _, err := intake.PollOnce(context.Background(), ""); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	admitted := store.admitted()
	if len(admitted) != 1 || len(admitted[0].Body) != maxWebhookBody {
		t.Fatalf("admitted = %d envelopes, want one carrying %d bytes", len(admitted), maxWebhookBody)
	}
}

func awaitAckWhileRunning(t *testing.T, harness *relayHarness, stopped <-chan error) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	poll := time.NewTimer(5 * time.Millisecond)
	defer poll.Stop()
	for acked := false; !acked; {
		poll.Reset(5 * time.Millisecond)
		select {
		case err := <-stopped:
			t.Fatalf("Run stopped after a failed poll: %v", err)
		case <-deadline:
			t.Fatal("no acknowledgement after the failed poll")
		case <-poll.C:
		}
		harness.mu.Lock()
		acked = len(harness.acks) > 0
		harness.mu.Unlock()
	}
}

func TestRelayRunSurvivesFailedPoll(t *testing.T) {
	envelope := signedEnvelope(relayFixtureKey, "delivery-1", "issues", []byte(`{"action":"opened"}`), time.Now())
	harness := newRelayHarness(t, []Envelope{envelope})
	harness.failed = 1
	store := &fakeIntakeStore{failAfter: -1}
	intake := testRelayIntake(t, harness.server, store)
	intake.Period = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- intake.Run(ctx, "") }()

	awaitAckWhileRunning(t, harness, stopped)
	cancel()
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run after cancel = %v", err)
	}
	harness.mu.Lock()
	pulls, first := harness.pulls, harness.acks[0]
	harness.mu.Unlock()
	if pulls < 2 || first != "delivery-1" {
		t.Fatalf("pulls = %d, first ack = %q", pulls, first)
	}
	if admitted := store.admitted(); len(admitted) == 0 || admitted[0].DeliveryID != "delivery-1" {
		t.Fatalf("admitted = %+v", admitted)
	}
}

func (tc relaySettlement) checkError(t *testing.T, err error) {
	t.Helper()
	if (err != nil) != (tc.wantErr || tc.wantJoined) {
		t.Fatalf("unexpected settlement error: %v", err)
	}
	if tc.saveErr != nil && !errors.Is(err, tc.saveErr) {
		t.Errorf("lost cursor save error: %v", err)
	}
	if tc.wantJoined && (!strings.Contains(err.Error(), "intake store unavailable") || !strings.Contains(err.Error(), "500")) {
		t.Errorf("expected both admission and acknowledgement errors, got %v", err)
	}
}

type relaySettlement struct {
	name, after, wantNext       string
	count, failAfter, ackStatus int
	next                        *string
	saveErr                     error
	wantErr, wantJoined         bool
	wantAcks, wantSaves         []string
}

func TestRelayPollOnceCursorSettlement(t *testing.T) {
	t.Parallel()
	errSave := errors.New("relay test: save cursor failed")
	echoNext := "delivery-0"
	cases := []relaySettlement{
		{name: "full success", count: 2, failAfter: -1, wantNext: "delivery-2", wantAcks: []string{"delivery-2"}, wantSaves: []string{"delivery-2"}},
		{name: "empty page echoes after", failAfter: -1, next: &echoNext, after: "delivery-0", wantNext: "delivery-0"},
		{name: "ack failure keeps previous cursor", count: 2, failAfter: -1, ackStatus: http.StatusInternalServerError, after: "delivery-0", wantErr: true, wantNext: "delivery-0", wantAcks: []string{"delivery-2"}},
		{name: "save failure keeps previous cursor", count: 2, failAfter: -1, after: "delivery-0", saveErr: errSave, wantErr: true, wantNext: "delivery-0", wantAcks: []string{"delivery-2"}, wantSaves: []string{"delivery-2"}},
		{name: "partial admission saves prefix", count: 3, failAfter: 1, wantErr: true, wantNext: "delivery-1", wantAcks: []string{"delivery-1"}, wantSaves: []string{"delivery-1"}},
		{name: "partial admission ack failure joins causes", count: 3, failAfter: 1, ackStatus: http.StatusInternalServerError, after: "delivery-0", wantJoined: true, wantNext: "delivery-0", wantAcks: []string{"delivery-1"}},
		{name: "opaque continuation", count: 2, failAfter: -1, next: new("page-token"), wantNext: "page-token", wantAcks: []string{"delivery-2"}, wantSaves: []string{"page-token"}},
		{name: "empty continuation", count: 2, failAfter: -1, next: new(""), wantNext: "delivery-2", wantAcks: []string{"delivery-2"}, wantSaves: []string{"delivery-2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			items := make([]Envelope, tc.count)
			for i := range items {
				items[i] = signedEnvelope(relayFixtureKey, fmt.Sprintf("delivery-%d", i+1), "issues", []byte(`{"action":"opened"}`), time.Now())
			}
			harness := newRelayHarness(t, items)
			harness.mu.Lock()
			harness.ack, harness.next = tc.ackStatus, tc.next
			harness.mu.Unlock()
			store := &fakeIntakeStore{failAfter: tc.failAfter}
			intake := testRelayIntake(t, harness.server, store)
			var saves []string
			intake.SaveAfter = func(_ context.Context, after string) error {
				saves = append(saves, after)
				return tc.saveErr
			}
			next, err := intake.PollOnce(t.Context(), tc.after)
			tc.checkError(t, err)
			harness.mu.Lock()
			acks := slices.Clone(harness.acks)
			harness.mu.Unlock()
			if next != tc.wantNext || !slices.Equal(acks, tc.wantAcks) || !slices.Equal(saves, tc.wantSaves) {
				t.Errorf("next=%q acknowledgements=%v saves=%v; want %q, %v, %v", next, acks, saves, tc.wantNext, tc.wantAcks, tc.wantSaves)
			}
		})
	}
}

func testPollClient(t *testing.T, server *httptest.Server) *github.Client {
	t.Helper()
	client, err := github.NewClient(github.ClientConfig{
		BaseURL:      server.URL,
		Repositories: []github.Repository{{Owner: "octo", Name: "repo"}},
		Policy:       "bot",
	}, stubCredential{}, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

func readBody(t *testing.T, r *http.Request) []byte {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return raw
}
