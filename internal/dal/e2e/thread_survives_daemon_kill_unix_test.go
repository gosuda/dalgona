//go:build unix

package e2e

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/testdir"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/llmstub"
)

type durabilityRun struct {
	bin, home, workspace string
	env                  []string
}

type durabilityEvents chan string

func (events durabilityEvents) Notification(method string, params jsontext.Value) {
	if method == "item/agentMessage/delta" || method == "turn/completed" {
		select {
		case events <- string(params):
		default:
		}
	}
}

func (durabilityEvents) Request(_ context.Context, method string, _ jsontext.Value) (any, error) {
	return nil, fmt.Errorf("unexpected daemon request %s", method)
}

func newDurabilityRun(t *testing.T) durabilityRun {
	t.Helper()
	const fixture = "testdata/thread_survives_daemon_kill.json"
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	script, err := llmstub.Parse(fixture, data)
	if err != nil {
		t.Fatal(err)
	}
	stub := newStub(t, script, new(bytes.Buffer))
	home := testdir.Short(t)
	writePTYConfig(t, home, stub.URL+"/v1")
	bin := filepath.Join(t.TempDir(), "dalgona")
	build := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", bin, "./cmd/dalgona")
	build.Dir = ptyRepoRoot(t)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build dalgona: %v: %s", err, output)
	}
	return durabilityRun{bin, home, newPTYWorkspace(t), cleanProcessEnv([]string{
		"HOME=" + t.TempDir(), "DAL_HOME=" + home, "DALGONA_HOME=" + home, "LOCAL_LLM_KEY=" + stubKey,
	})}
}

func (run durabilityRun) start(t *testing.T, events durabilityEvents) (*exec.Cmd, *rpc.Conn) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), run.bin, "daemon")
	cmd.Dir, cmd.Env, cmd.Stderr = run.workspace, run.env, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		socket, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(run.home, "dalgona.sock"))
		if err == nil {
			client := rpc.Dial(t.Context(), socket, events)
			t.Cleanup(func() { _ = client.Close() })
			params := map[string]any{"clientInfo": map[string]string{"name": "durability", "version": "1"}}
			if err = client.Call(ctx, "initialize", params, nil); err != nil {
				t.Fatal(err)
			}
			return cmd, client
		}
		select {
		case <-ctx.Done():
			t.Fatalf("daemon readiness: %v", err)
		case <-tick.C:
		}
	}
}

func (run durabilityRun) prompt(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, run.bin, args...)
	cmd.Dir, cmd.Env, cmd.Stderr = run.workspace, run.env, os.Stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v: %s", args, err, output)
	}
	lines := bytes.Split(bytes.TrimSpace(output), []byte("\n"))
	var result struct {
		Thread string `json:"thread"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(lines[len(lines)-1], &result); err != nil || result.Status != "completed" || result.Thread == "" {
		t.Fatalf("terminal result: %s (%v)", output, err)
	}
	return result.Thread
}

type durabilityTurn struct {
	Status string `json:"status"`
	Items  []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Status  string `json:"status"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"items"`
}

func durabilityExport(t *testing.T, client *rpc.Conn, id string) []durabilityTurn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var response struct {
		Content string `json:"content"`
	}
	if err := client.Call(ctx, "dalgona/thread/export", map[string]string{"threadId": id, "format": "json"}, &response); err != nil {
		t.Fatal(err)
	}
	var thread struct {
		ID    string           `json:"id"`
		Turns []durabilityTurn `json:"turns"`
	}
	if err := json.Unmarshal([]byte(response.Content), &thread); err != nil || thread.ID != id {
		t.Fatalf("thread export: %v: %s", err, response.Content)
	}
	return thread.Turns
}

func (turn durabilityTurn) exchange() (prompt, reply, command string) {
	for _, item := range turn.Items {
		switch item.Type {
		case "userMessage":
			for _, part := range item.Content {
				prompt += part.Text
			}
		case "agentMessage":
			reply += item.Text
		case "commandExecution":
			command += item.Status
		}
	}
	return prompt, reply, command
}

func assertDurabilityHistory(t *testing.T, turns []durabilityTurn) {
	t.Helper()
	if len(turns) != 3 {
		t.Fatalf("want three exchanges after restart, got %d: %+v", len(turns), turns)
	}
	prompts := []string{"remember cedar", "append a tally", "continue with maple"}
	replies := []string{"Cedar recorded.", "Tally recovered.", "Maple recorded."}
	for i, turn := range turns {
		prompt, reply, command := turn.exchange()
		if turn.Status != "completed" || prompt != prompts[i] || reply != replies[i] || command != []string{"", "completed", ""}[i] {
			t.Fatalf("unexpected exchange %d: %+v", i+1, turn)
		}
	}
}

func (run durabilityRun) assertJournal(t *testing.T, id string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(run.home, "sessions", id, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var completed int
	for i, line := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		var record struct {
			Seq int `json:"seq"`
			Ev  struct {
				Type string `json:"type"`
			} `json:"ev"`
		}
		if err := json.Unmarshal(line, &record); err != nil || record.Seq != i+1 {
			t.Fatalf("journal line %d has seq %d: %v", i+1, record.Seq, err)
		}
		if record.Ev.Type == "turn.completed" {
			completed++
		}
	}
	if completed != 3 {
		t.Fatalf("journal has %d completed turns, want 3", completed)
	}
}

func waitForRecoveredTally(t *testing.T, restarted *rpc.Conn, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		turns := durabilityExport(t, restarted, id)
		if len(turns) == 2 && turns[1].Status == "completed" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("recovery did not finish: %+v", turns)
		case <-tick.C:
		}
	}
}

func TestThreadSurvivesDaemonKill(t *testing.T) {
	run := newDurabilityRun(t)
	events := make(durabilityEvents, 1)
	daemon, client := run.start(t, events)
	id := run.prompt(t, "--approval", "yolo", "--sandbox", "off", "-p", "remember cedar", "--json")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := client.Call(ctx, "thread/resume", map[string]string{"threadId": id}, nil); err != nil {
		t.Fatal(err)
	}
	input := []map[string]string{{"type": "text", "text": "append a tally"}}
	if err := client.Call(ctx, "turn/start", map[string]any{"threadId": id, "input": input, "approvalPolicy": "never"}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if !strings.Contains(event, "Discard this fragment") {
			t.Fatalf("expected live second reply, got %s", event)
		}
	case <-ctx.Done():
		t.Fatal("no streaming reply after command")
	}
	if err := daemon.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = daemon.Wait()
	_, restarted := run.start(t, nil)
	waitForRecoveredTally(t, restarted, id)
	run.prompt(t, "--resume", id, "-p", "continue with maple", "--json")
	assertDurabilityHistory(t, durabilityExport(t, restarted, id))
	run.assertJournal(t, id)
	if counter, err := os.ReadFile(filepath.Join(run.workspace, "counter")); err != nil || string(counter) != "tally\n" {
		t.Fatalf("expected exactly one append, got %q: %v", counter, err)
	}
}
