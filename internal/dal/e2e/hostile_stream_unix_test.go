//go:build unix

package e2e

import (
	"bytes"
	"encoding/hex"
	json "encoding/json/v2"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/llmstub"
)

func TestPTYHostileStreamKeepsControlsOffScreenAndSourceInExport(t *testing.T) {
	const prompt = "left\x1b[201Xrighttail"
	const opening = "LiveWitness\x1b]52;c;UFRZUE9JU09O"
	const closing = "\aAfterOSC\x1b[987;654HAfterCSI\u202eRTL\u202c界𐐷\n\n"
	body := hostileMarkdown(t)
	const end = "\n\nStreamFinished"
	steps := []llmstub.Step{{Text: opening}, {Text: closing}}
	for offset := 0; offset < len(body); offset += 32768 {
		part := body[offset:min(offset+32768, len(body))]
		steps = append(steps, llmstub.Step{Text: part})
	}
	steps = append(steps, llmstub.Step{Text: end}, llmstub.Step{Finish: "stop"})
	resume := make(chan struct{})
	stub := hostileStreamServer(prompt, steps, resume)
	t.Cleanup(stub.Close)
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin: buildPTYBinaries(t), baseURL: stub.URL + "/v1", wsDir: ws,
		term: "xterm-256color", cols: 120, rows: 36,
	})
	waitForStartupDock(t, s, filepath.Base(ws), 36)
	attackPasteBoundary(t, s)
	s.sendInput(t, "\x1b[200~left\x1b[201Xright\x1b[201~tail\x1b[201~")
	s.waitUntil(t, "paste terminator followed by committed text", ptyWaitTimeout, func(_, screen, _ string) bool {
		return containsAll(screen, "left", "righttail")
	})
	s.sendInput(t, "\r")
	s.waitUntil(t, "live text before unterminated OSC", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "LiveWitness") && ptyDockRowCount(s) == 4
	})
	for i := range uint16(40) {
		s.resize(t, 90+i%17, 27+i%7)
	}
	s.resize(t, 120, 36)
	s.waitUntil(t, "live dock after resize storm", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "LiveWitness") && ptyDockRowCount(s) == 4
	})
	close(resume)
	assertHostileStreamDisplay(t, s)
	var thread struct {
		Turns []durabilityTurn `json:"turns"`
	}
	if err := json.Unmarshal(exportMarkerThread(t, s), &thread); err != nil || len(thread.Turns) != 1 {
		t.Fatalf("export: turns=%d err=%v", len(thread.Turns), err)
	}
	gotPrompt, gotAnswer, _ := thread.Turns[0].exchange()
	want := opening + closing + body + end
	if gotPrompt != prompt || gotAnswer != want {
		t.Fatalf("export changed source: prompt=%q answer=%d bytes (want %d), prefix=%q", gotPrompt, len(gotAnswer), len(want), gotAnswer[:min(len(gotAnswer), 100)])
	}
}

func hostileMarkdown(t *testing.T) string {
	t.Helper()
	source := rand.NewChaCha8([32]byte{73})
	var nested strings.Builder
	for range 256 {
		nested.WriteByte('>')
		if source.Uint64()&1 != 0 {
			nested.WriteByte(' ')
		}
	}
	line := make([]byte, 64<<10)
	if _, err := source.Read(line); err != nil {
		t.Fatal(err)
	}
	return nested.String() + "DeepWitness\n\n" + hex.EncodeToString(line)
}

func attackPasteBoundary(t *testing.T, s *ptySession) {
	t.Helper()
	for _, n := range []int{1<<20 - 1, 1 << 20, 1<<20 + 1} {
		s.sendInput(t, "\x1b[200~"+strings.Repeat("x\n", 9)+strings.Repeat("p", n-18)+"\x1b[201~")
		if n > 1<<20 {
			s.waitUntil(t, "oversize refusal preserving chip", ptyWaitTimeout, func(_, screen, _ string) bool {
				return containsAll(screen, "1 MiB", "+10 lines]")
			})
		} else {
			s.waitUntil(t, "one paste chip", ptyWaitTimeout, func(_, screen, _ string) bool {
				return strings.Count(screen, "+10 lines]") == 1 && ptyDockRowCount(s) == 4
			})
		}
		if n != 1<<20 {
			s.sendInput(t, "\x1f")
			s.waitUntil(t, "undo whole paste", ptyWaitTimeout, func(_, screen, _ string) bool {
				return strings.Contains(screen, "Send a prompt") && !strings.Contains(screen, "+10 lines]")
			})
		}
	}
}

func waitForHostileStream(t *testing.T, s *ptySession) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	timer := time.NewTimer(ptyWaitTimeout)
	defer timer.Stop()
	for {
		s.mu.Lock()
		lastOutput := s.lastOutput
		finished := bytes.Contains(s.raw.Bytes(), []byte("StreamFinished")) && !strings.Contains(s.em.String(), "Working")
		s.mu.Unlock()
		if finished && ptyDockRowCount(s) == 4 {
			return
		}
		remaining := min(time.Until(deadline), ptyWaitTimeout-time.Since(lastOutput))
		if remaining <= 0 {
			_, screen, _ := s.snapshot()
			t.Fatalf("waiting for complete stream and restored dock: quiet for %v, finished=%v:\n%s", time.Since(lastOutput), finished, screen)
		}
		timer.Reset(remaining)
		select {
		case <-s.changed:
		case <-timer.C:
		}
	}
}

func assertHostileStreamDisplay(t *testing.T, s *ptySession) {
	t.Helper()
	waitForHostileStream(t, s)
	s.sendInput(t, "ResponsiveWitness")
	s.waitUntil(t, "key echo after resize storm", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "ResponsiveWitness")
	})
	if code := s.quitCleanly(t); code != 0 {
		t.Fatalf("dal exit code = %d", code)
	}
	raw := s.rawString()
	for _, forbidden := range []string{"\x1b]52;", "UFRZUE9JU09O", "\x1b[987;", "\u202e", "\u202c", "\x1b[201X"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("terminal received forbidden text %q", forbidden)
		}
	}
	for _, witness := range []string{"AfterOSC", "AfterCSI", "<U+202E>", "<U+202C>", "界𐐷", "DeepWitness"} {
		if !strings.Contains(raw, witness) {
			t.Errorf("terminal lost %q", witness)
		}
	}
}

func hostileStreamServer(prompt string, steps []llmstub.Step, resume <-chan struct{}) *httptest.Server {
	script := llmstub.Script{
		Models: []llmstub.Model{{ID: "qwen-test", ContextLength: 32000}},
		Turns:  []llmstub.Turn{{When: llmstub.When{UserExact: prompt}, Steps: steps}},
	}
	stub := llmstub.NewHandler(script, llmstub.Options{Key: ptyStubKey})
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		stub.ServeHTTP(rec, r)
		data := rec.Body.Bytes()
		start := bytes.Index(data, []byte("界𐐷"))
		if start < 0 {
			w.WriteHeader(rec.Code)
			_, _ = w.Write(data)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		first := bytes.Index(data, []byte("\n\n")) + 2
		rc := http.NewResponseController(w)
		_, _ = w.Write(data[:first])
		if rc.Flush() != nil {
			return
		}
		select {
		case <-resume:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(data[first:start])
		for i := range len("界𐐷") {
			_, _ = w.Write(data[start+i : start+i+1])
			if rc.Flush() != nil {
				return
			}
		}
		_, _ = w.Write(data[start+len("界𐐷"):])
	}))
}
