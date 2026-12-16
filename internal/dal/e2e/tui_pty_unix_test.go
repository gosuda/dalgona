//go:build unix

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/creack/pty"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/tui"
)

const (
	ptyStubKey       = "sk-pty-e2e"
	ptyFixtureScript = "testdata/tui_pty.json"
	ptyWaitTimeout   = 25 * time.Second
	ptyBuildTimeout  = 2 * time.Minute
	ptyExitTimeout   = 10 * time.Second
	ptyLeakTimeout   = 3 * time.Second
	ptySettleQuiet   = 80 * time.Millisecond
	ptyArmHoldCheck  = 140 * time.Millisecond
	ptyFaintHairline = "\x1b[38;2;111;110;105m"
)

var kittyUploadIDPattern = regexp.MustCompile(`\x1b_Ga=T,U=1,f=100,q=2,i=(\d+),`)

type ptyBinaries struct {
	dir     string
	dal     string
	llmstub string
}

type stubProcess struct {
	cmd        *exec.Cmd
	baseURL    string
	recordPath string
	mu         sync.Mutex
	stderr     bytes.Buffer
	exitedDone chan struct{}
	stderrDone chan struct{}
	exitErr    error
	stopOnce   sync.Once
}

type ptyLaunchOpts struct {
	bin      ptyBinaries
	baseURL  string
	wsDir    string
	term     string
	extraEnv []string
	cols     uint16
	rows     uint16
}

type ptySession struct {
	cmd         *exec.Cmd
	ptmx        *os.File
	em          *cvt.Emulator
	mu          sync.Mutex
	writeMu     sync.Mutex
	raw         bytes.Buffer
	lastOutput  time.Time
	changed     chan struct{}
	ptyReadDone chan struct{}
	replyDone   chan struct{}
	exitedDone  chan struct{}
	exitErr     error
	closeOnce   sync.Once
	cols        int
	rows        int
}

func TestTUIPTY(t *testing.T) {
	bin := buildPTYBinaries(t)

	t.Run("startup_welcome_dock", func(t *testing.T) {
		runPTYStartupScenario(t, bin)
	})
	t.Run("diagram_review_modes_and_kitty_cleanup", func(t *testing.T) {
		runPTYDiagramKittyScenario(t, bin)
		runPTYDiagramItermScenario(t, bin)
	})
	t.Run("approval_arming_and_steer", func(t *testing.T) {
		runPTYApprovalArmingSteerScenario(t, bin)
	})
	t.Run("resize_and_clean_exit", func(t *testing.T) {
		runPTYResizeCleanExitScenario(t, bin)
	})

	assertNoLeakedProcesses(t, bin.dir)
}

func runPTYStartupScenario(t *testing.T, bin ptyBinaries) {
	t.Helper()
	stub := startLLMStubProcess(t, bin)
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin:     bin,
		baseURL: stub.baseURL,
		wsDir:   ws,
		term:    "xterm-256color",
		cols:    120,
		rows:    36,
	})

	waitForStartupDock(t, s, filepath.Base(ws), 36)
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	assertStartupVisuals(t, s, filepath.Base(ws))
	assertBinarySlashPaletteParity(t, s)

	exitCode := s.quitCleanly(t)
	if exitCode != 0 {
		t.Fatalf("dal exit code = %d, want 0", exitCode)
	}
	history, screen, _ := s.snapshot()
	if !strings.Contains(history+"\n"+screen, "resume with dal --resume ") {
		t.Fatalf("missing clean exit resume line:\nhistory:\n%s\nscreen:\n%s", history, screen)
	}
	stub.stop()
	assertNoLeakedProcesses(t, bin.dir)
}

func runPTYDiagramKittyScenario(t *testing.T, bin ptyBinaries) {
	t.Helper()
	stub := startLLMStubProcess(t, bin)
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin:     bin,
		baseURL: stub.baseURL,
		wsDir:   ws,
		term:    "xterm-kitty",
		cols:    120,
		rows:    36,
	})

	waitForStartupDock(t, s, filepath.Base(ws), 36)
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	s.sendInput(t, "show diagrams\r")

	s.waitUntil(t, "d2 and mermaid diagrams rendered", ptyWaitTimeout, func(history, screen, _ string) bool {
		all := history + "\n" + screen
		return strings.Contains(all, "diagram d2 ·") &&
			strings.Contains(all, "diagram mermaid ·") &&
			strings.Contains(all, "Diagrams ready.")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	assertDiagramsRenderedNotFailed(t, s)

	s.sendInput(t, "\x0f")
	s.waitUntil(t, "review alt-screen open", ptyWaitTimeout, func(_, _, _ string) bool {
		return s.isAltScreen() && strings.HasPrefix(s.physicalRow(0), "Review · ")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)

	stepToDiagramAndCycleKitty(t, s, "diagram mermaid", []string{"alpha", "beta"}, []string{"graph LR", "alpha --> beta"})
	stepToDiagramAndCycleKitty(t, s, "diagram d2", []string{"client", "server"}, []string{"client -> server: request"})

	s.sendInput(t, "q")
	s.waitUntil(t, "review closed back to primary dock", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !s.isAltScreen() && strings.Contains(screen, "local/qwen-test")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)

	exitCode := s.quitCleanly(t)
	if exitCode != 0 {
		t.Fatalf("dal kitty exit code = %d, want 0", exitCode)
	}
	_, _, raw := s.snapshot()
	assertKittyCleanup(t, raw, 2)
	stub.stop()
	assertNoLeakedProcesses(t, bin.dir)
}

func assertDiagramsRenderedNotFailed(t *testing.T, s *ptySession) {
	t.Helper()
	history, screen, _ := s.snapshot()
	all := history + "\n" + screen
	if strings.Contains(all, "render failed") {
		t.Fatalf("diagram worker fell back to render failed:\n%s", all)
	}
	for _, want := range []string{"client", "server", "alpha", "beta"} {
		if !strings.Contains(all, want) {
			t.Fatalf("rendered diagram transcript missing %q:\n%s", want, all)
		}
	}
}

func stepToDiagramAndCycleKitty(t *testing.T, s *ptySession, headerWant string, boxTokens, sourceTokens []string) {
	t.Helper()
	s.sendInput(t, "[")
	s.waitUntil(t, headerWant+" box mode", ptyWaitTimeout, func(_, _, _ string) bool {
		head := s.physicalRow(0)
		return strings.Contains(head, headerWant) && strings.Contains(head, "· box")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	assertReviewFrameBounded(t, s, 120, 36, headerWant, "· box")
	assertScreenHasAll(t, s, headerWant+" box art", boxTokens...)

	beforeUploads := len(kittyUploadIDs(s.rawString()))
	s.sendInput(t, "m")
	s.waitUntil(t, headerWant+" image mode", ptyWaitTimeout, func(_, _, raw string) bool {
		return strings.Contains(s.physicalRow(0), "· image") &&
			len(kittyUploadIDs(raw)) > beforeUploads &&
			strings.ContainsRune(raw, kitty.Placeholder)
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	assertReviewFrameBounded(t, s, 120, 36, headerWant, "· image")

	s.sendInput(t, "m")
	s.waitUntil(t, headerWant+" source mode", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(s.physicalRow(0), "· source") && containsAll(screen, sourceTokens...)
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	assertReviewFrameBounded(t, s, 120, 36, headerWant, "· source")

	s.sendInput(t, "m")
	s.waitUntil(t, headerWant+" cycled back to box mode", ptyWaitTimeout, func(_, _, _ string) bool {
		return strings.Contains(s.physicalRow(0), "· box")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
}

func runPTYDiagramItermScenario(t *testing.T, bin ptyBinaries) {
	t.Helper()
	stub := startLLMStubProcess(t, bin)
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin:      bin,
		baseURL:  stub.baseURL,
		wsDir:    ws,
		term:     "xterm-256color",
		extraEnv: []string{"TERM_PROGRAM=iTerm.app"},
		cols:     120,
		rows:     36,
	})

	waitForStartupDock(t, s, filepath.Base(ws), 36)
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	s.sendInput(t, "show diagrams\r")
	s.waitUntil(t, "iterm diagrams rendered", ptyWaitTimeout, func(history, screen, _ string) bool {
		all := history + "\n" + screen
		return strings.Contains(all, "diagram mermaid ·") && strings.Contains(all, "Diagrams ready.")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)

	s.sendInput(t, "\x0f")
	s.waitUntil(t, "iterm review opened", ptyWaitTimeout, func(_, _, _ string) bool {
		return s.isAltScreen() && strings.HasPrefix(s.physicalRow(0), "Review · ")
	})
	s.sendInput(t, "[")
	s.waitUntil(t, "iterm mermaid box mode", ptyWaitTimeout, func(_, _, _ string) bool {
		head := s.physicalRow(0)
		return strings.Contains(head, "diagram mermaid") && strings.Contains(head, "· box")
	})
	s.sendInput(t, "m")
	s.waitUntil(t, "iterm OSC 1337 image emitted", ptyWaitTimeout, func(_, _, raw string) bool {
		return strings.Contains(s.physicalRow(0), "· image") && strings.Contains(raw, "\x1b]1337;File=")
	})
	assertReviewFrameBounded(t, s, 120, 36, "diagram mermaid", "· image")
	s.sendInput(t, "m")
	s.waitUntil(t, "iterm mermaid source mode", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(s.physicalRow(0), "· source") && strings.Contains(screen, "alpha --> beta")
	})
	assertReviewFrameBounded(t, s, 120, 36, "diagram mermaid", "· source")
	s.sendInput(t, "\x1b")
	s.waitUntil(t, "iterm review closed", ptyWaitTimeout, func(_, _, _ string) bool {
		return !s.isAltScreen()
	})
	if exitCode := s.quitCleanly(t); exitCode != 0 {
		t.Fatalf("dal iterm exit code = %d, want 0", exitCode)
	}
	stub.stop()
	assertNoLeakedProcesses(t, bin.dir)
}

func runPTYApprovalArmingSteerScenario(t *testing.T, bin ptyBinaries) {
	t.Helper()
	stub := startLLMStubProcess(t, bin)
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin:     bin,
		baseURL: stub.baseURL,
		wsDir:   ws,
		term:    "xterm-256color",
		cols:    120,
		rows:    36,
	})

	waitForStartupDock(t, s, filepath.Base(ws), 36)
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	s.sendInput(t, "run approved command\r")

	s.waitUntil(t, "unarmed approval card shown", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Approval · Run command") &&
			strings.Contains(screen, "y accept · arming…")
	})
	s.sendInput(t, "y")
	time.Sleep(ptyArmHoldCheck)
	assertApprovalStillOpen(t, s, "early y inside 500ms arming window")

	s.waitUntil(t, "approval card armed past 500ms", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Approval · Run command") &&
			strings.Contains(screen, "y accept") &&
			!strings.Contains(screen, "arming…")
	})

	steerWhileApprovingAndAccept(t, s)
	assertSteerRecordedWithToolResult(t, stub.recordPath)

	if exitCode := s.quitCleanly(t); exitCode != 0 {
		t.Fatalf("dal approval exit code = %d, want 0", exitCode)
	}
	stub.stop()
	assertNoLeakedProcesses(t, bin.dir)
}

func steerWhileApprovingAndAccept(t *testing.T, s *ptySession) {
	t.Helper()
	s.sendInput(t, "\t")
	s.waitUntil(t, "steer mode active on approval card", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Approval · Run command") &&
			strings.Contains(screen, "Enter steer")
	})
	s.sendInput(t, "also note steered")
	s.waitUntil(t, "steer draft echoed in composer", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "also note steered") &&
			strings.Contains(screen, "Approval · Run command")
	})
	s.sendInput(t, "\r")
	s.waitUntil(t, "steer submitted and approval re-armed", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Approval · Run command") &&
			strings.Contains(screen, "y accept · arming…")
	})
	s.sendInput(t, "y")
	time.Sleep(ptyArmHoldCheck)
	assertApprovalStillOpen(t, s, "early y after steer re-arm")

	s.waitUntil(t, "re-armed approval ready past 500ms", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Approval · Run command") &&
			strings.Contains(screen, "y accept") &&
			!strings.Contains(screen, "arming…")
	})
	s.sendInput(t, "y")
	s.waitUntil(t, "approved command and steered answer finished", ptyWaitTimeout, func(history, screen, _ string) bool {
		all := history + "\n" + screen
		return !strings.Contains(screen, "Approval · Run command") &&
			strings.Contains(all, "Approved and steered cleanly.")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
}

func assertApprovalStillOpen(t *testing.T, s *ptySession, phase string) {
	t.Helper()
	history, screen, _ := s.snapshot()
	if !strings.Contains(screen, "Approval · Run command") {
		t.Fatalf("%s: approval closed prematurely:\n%s", phase, screen)
	}
	if strings.Contains(history+"\n"+screen, "Approved and steered cleanly.") {
		t.Fatalf("%s: turn completed before approval armed:\n%s", phase, screen)
	}
}

func assertSteerRecordedWithToolResult(t *testing.T, recordPath string) {
	t.Helper()
	raw, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatalf("read llmstub record %s: %v", recordPath, err)
	}
	var turns []string
	var steeredBody string
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var entry struct {
			Turn string `json:"turn"`
			Body any    `json:"body"`
		}
		if err = json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("decode record line %q: %v", line, err)
		}
		turns = append(turns, entry.Turn)
		if entry.Turn == "t-exec-steered" {
			steeredBody = line
		}
	}
	if !slices.Equal(turns, []string{"t-exec-approve", "t-exec-steered"}) {
		t.Fatalf("recorded turns = %v, want [t-exec-approve t-exec-steered]", turns)
	}
	for _, want := range []string{"approved-ok", "also note steered"} {
		if !strings.Contains(steeredBody, want) {
			t.Fatalf("steered request missing %q:\n%s", want, steeredBody)
		}
	}
}

func runPTYResizeCleanExitScenario(t *testing.T, bin ptyBinaries) {
	t.Helper()
	stub := startLLMStubProcess(t, bin)
	ws := newPTYWorkspace(t)
	wsName := filepath.Base(ws)
	s := startPTYSession(t, ptyLaunchOpts{
		bin:     bin,
		baseURL: stub.baseURL,
		wsDir:   ws,
		term:    "xterm-256color",
		cols:    120,
		rows:    36,
	})

	waitForStartupDock(t, s, wsName, 36)
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)

	s.sendInput(t, "?")
	s.waitUntil(t, "help panel open at 120x36", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "╭─ Keys") && strings.Contains(screen, "╰─ ")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	assertPanelAndDockFit(t, s, 120, 36)

	resizeAndVerifyHelpDock(t, s, 60, 24, "")
	resizeAndVerifyHelpDock(t, s, 120, 36, "local/qwen-test")

	s.sendInput(t, "\x1b")
	s.waitUntil(t, "help panel closed after resize", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !strings.Contains(screen, "╭─ Keys") && strings.Contains(s.physicalRow(35), "dal")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)

	s.sendInput(t, "hello\r")
	s.waitUntil(t, "post-resize prompt answered", ptyWaitTimeout, func(history, screen, _ string) bool {
		return strings.Contains(history+"\n"+screen, "Hello from pty e2e.")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)

	if exitCode := s.quitCleanly(t); exitCode != 0 {
		t.Fatalf("dal resize exit code = %d, want 0", exitCode)
	}
	stub.stop()
	assertNoLeakedProcesses(t, bin.dir)
}

func resizeAndVerifyHelpDock(t *testing.T, s *ptySession, cols, rows uint16, wantModel string) {
	t.Helper()
	w, h := int(cols), int(rows)
	s.resize(t, cols, rows)
	s.waitUntil(t, fmt.Sprintf("panel and dock settled at %dx%d", w, h), ptyWaitTimeout, func(_, screen, _ string) bool {
		bottom := s.physicalRow(h - 1)
		if !strings.Contains(bottom, "dal") || (wantModel != "" && !strings.Contains(bottom, wantModel)) {
			return false
		}
		return strings.Contains(screen, "╭─ Keys") && strings.Contains(screen, "╰─ ") && findHairlineRow(s, w, h) >= 0
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	assertPanelAndDockFit(t, s, w, h)
}

func waitForStartupDock(t *testing.T, s *ptySession, wsName string, rows int) {
	t.Helper()
	s.waitUntil(t, "startup welcome and bottom dock", ptyWaitTimeout, func(history, screen, _ string) bool {
		all := history + "\n" + screen
		bottom := s.physicalRow(rows - 1)
		return strings.Contains(all, "local/qwen-test") &&
			strings.Contains(all, wsName) &&
			strings.Contains(screen, "Send a prompt") &&
			strings.Contains(bottom, "local/qwen-test") &&
			strings.Contains(bottom, "dal")
	})
}

func assertStartupVisuals(t *testing.T, s *ptySession, wsName string) {
	t.Helper()
	history, screen, raw := s.snapshot()
	all := history + "\n" + screen
	if !hasWelcomeLine(all, wsName) {
		t.Fatalf("welcome row missing product and workspace %q:\n%s", wsName, all)
	}
	assertStartupDockAndBand(t, s, screen, wsName)
	assertStartupRawBytes(t, raw)
}

func assertStartupDockAndBand(t *testing.T, s *ptySession, screen, wsName string) {
	t.Helper()
	hairlineY := findHairlineRow(s, 120, 36)
	if hairlineY < 0 {
		t.Fatalf("faint dock hairline missing from 120x36 screen:\n%s", screen)
	}
	assertHairlineStyledFaintNoBg(t, s, hairlineY, 119)
	promptRow := s.physicalRow(hairlineY + 1)
	if !strings.HasPrefix(promptRow, "› ") || !strings.Contains(promptRow, "Send a prompt") {
		t.Fatalf("prompt row %d = %q, want clean prompt with placeholder", hairlineY+1, promptRow)
	}
	cx, cy := s.cursorPos()
	if cx != 2 || cy != hairlineY+1 {
		t.Fatalf("cursor = (%d,%d), want (2,%d)", cx, cy, hairlineY+1)
	}
	bottom := s.physicalRow(35)
	for _, want := range []string{"local/qwen-test", "?", wsName, "dal"} {
		if !strings.Contains(bottom, want) {
			t.Fatalf("status band row 35 = %q, missing %q", bottom, want)
		}
	}
}

func assertStartupRawBytes(t *testing.T, raw string) {
	t.Helper()
	if !strings.Contains(raw, ptyFaintHairline) {
		t.Fatalf("raw PTY bytes lack faint hairline SGR %q", ptyFaintHairline)
	}
	for _, forbidden := range []string{"\x1b[2J", "\x1b[3J"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("startup raw PTY output emitted forbidden clear sequence %q", forbidden)
		}
	}
}

func hasWelcomeLine(text, wsName string) bool {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "dal ") {
			continue
		}
		joined := joinWelcomeContinuation(lines[i:])
		if strings.Contains(joined, "·") && strings.Contains(joined, wsName) {
			return true
		}
	}
	return false
}

func joinWelcomeContinuation(lines []string) string {
	var b strings.Builder
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if i > 0 && isWelcomeStop(trimmed) {
			break
		}
		b.WriteString(trimmed)
	}
	return b.String()
}

func isWelcomeStop(trimmed string) bool {
	return strings.HasPrefix(trimmed, "started ") || strings.HasPrefix(trimmed, "─────")
}

func findHairlineRow(s *ptySession, cols, rows int) int {
	want := strings.Repeat("─", cols-1)
	for y := range rows {
		if strings.TrimRight(s.physicalRow(y), " ") == want {
			return y
		}
	}
	return -1
}

func assertHairlineStyledFaintNoBg(t *testing.T, s *ptySession, y, width int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	wantFg := color.NRGBA{R: 111, G: 110, B: 105, A: 255}
	for x := range width {
		cell := s.em.CellAt(x, y)
		if cell == nil || cell.Content != "─" {
			t.Fatalf("hairline cell (%d,%d) = %#v, want ─", x, y, cell)
		}
		if cell.Style.Bg != nil {
			t.Fatalf("hairline cell (%d,%d) has background fill %v", x, y, cell.Style.Bg)
		}
		if cell.Style.Fg == nil || color.NRGBAModel.Convert(cell.Style.Fg) != wantFg {
			t.Fatalf("hairline cell (%d,%d) fg = %v, want %v", x, y, cell.Style.Fg, wantFg)
		}
	}
}

func assertReviewFrameBounded(t *testing.T, s *ptySession, cols, rows int, wantHeader ...string) {
	t.Helper()
	if !s.isAltScreen() {
		t.Fatal("review frame is not on the alternate screen")
	}
	assertReviewChrome(t, s, rows, wantHeader...)
	assertRowsFitWidth(t, s, cols, rows)
}

func assertReviewChrome(t *testing.T, s *ptySession, rows int, wantHeader ...string) {
	t.Helper()
	head := s.physicalRow(0)
	if !strings.HasPrefix(head, "Review · ") {
		t.Fatalf("review row 0 = %q, want Review header", head)
	}
	for _, token := range wantHeader {
		if !strings.Contains(head, token) {
			t.Fatalf("review header %q missing %q", head, token)
		}
	}
	foot := s.physicalRow(rows - 2)
	if !strings.Contains(foot, "m mode") || !strings.Contains(foot, "Esc close") {
		t.Fatalf("review footer row %d = %q, want diagram mode and close hints", rows-2, foot)
	}
	if tail := strings.TrimSpace(s.physicalRow(rows - 1)); tail != "" {
		t.Fatalf("review overflowed onto bottom row %d: %q", rows-1, tail)
	}
}

func assertRowsFitWidth(t *testing.T, s *ptySession, cols, rows int) {
	t.Helper()
	for y := range rows {
		row := strings.TrimRight(s.physicalRow(y), " ")
		if w := ansi.StringWidth(row); w > cols {
			t.Fatalf("row %d exceeds %d columns (%d): %q", y, cols, w, row)
		}
	}
}

func assertPanelAndDockFit(t *testing.T, s *ptySession, cols, rows int) {
	t.Helper()
	if s.isAltScreen() {
		t.Fatalf("unexpected alt-screen active at %dx%d", cols, rows)
	}
	if !strings.Contains(s.physicalRow(rows-1), "dal") {
		t.Fatalf("status band not anchored on bottom row %d at %dx%d: %q", rows-1, cols, rows, s.physicalRow(rows-1))
	}
	assertRowsFitWidth(t, s, cols, rows)
}

func assertScreenHasAll(t *testing.T, s *ptySession, label string, wants ...string) {
	t.Helper()
	_, screen, _ := s.snapshot()
	for _, want := range wants {
		if !strings.Contains(screen, want) {
			t.Fatalf("%s missing %q:\n%s", label, want, screen)
		}
	}
}

func containsAll(text string, wants ...string) bool {
	for _, want := range wants {
		if !strings.Contains(text, want) {
			return false
		}
	}
	return true
}

func kittyUploadIDs(raw string) []string {
	matches := kittyUploadIDPattern.FindAllStringSubmatch(raw, -1)
	ids := make([]string, 0, len(matches))
	for _, match := range matches {
		if !slices.Contains(ids, match[1]) {
			ids = append(ids, match[1])
		}
	}
	return ids
}

func assertKittyCleanup(t *testing.T, raw string, minIDs int) {
	t.Helper()
	ids := kittyUploadIDs(raw)
	if len(ids) < minIDs {
		t.Fatalf("kitty upload ids = %v, want at least %d", ids, minIDs)
	}
	for _, id := range ids {
		uploadPrefix := "\x1b_Ga=T,U=1,f=100,q=2,i=" + id + ","
		cleanupSeq := "\x1b_Ga=d,d=i,i=" + id + ",q=2\x1b\\"
		upAt := strings.Index(raw, uploadPrefix)
		delAt := strings.Index(raw, cleanupSeq)
		if upAt < 0 || delAt < 0 || delAt < upAt {
			t.Fatalf("kitty image %s missing ordered d=i cleanup: upload=%d delete=%d", id, upAt, delAt)
		}
	}
}

func buildPTYBinaries(t *testing.T) ptyBinaries {
	t.Helper()
	dir := t.TempDir()
	root := ptyRepoRoot(t)
	ctx, cancel := context.WithTimeout(t.Context(), ptyBuildTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", dir+string(filepath.Separator), "./cmd/dal", "./llmstub/cmd/llmstub")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build dal and llmstub: %v\n%s", err, out)
	}
	return ptyBinaries{
		dir:     dir,
		dal:     filepath.Join(dir, "dal"),
		llmstub: filepath.Join(dir, "llmstub"),
	}
}

func ptyRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "../../.."))
}

func newPTYWorkspace(t *testing.T) string {
	t.Helper()
	ws := filepath.Join(t.TempDir(), "pty-ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "hello.txt"), []byte("hello from pty workspace\n"), 0o600); err != nil {
		t.Fatalf("seed workspace file: %v", err)
	}
	return ws
}

func startLLMStubProcess(t *testing.T, bin ptyBinaries) *stubProcess {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	scriptPath := filepath.Join(wd, ptyFixtureScript)
	recordPath := filepath.Join(t.TempDir(), "requests.jsonl")
	pr, pw := io.Pipe()
	cmd := exec.Command(bin.llmstub, "-listen", "127.0.0.1:0", "-script", scriptPath, "-key", ptyStubKey, "-record", recordPath)
	cmd.Env = cleanProcessEnv(nil)
	cmd.Stderr = pw
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		t.Fatalf("start llmstub: %v", err)
	}
	proc := &stubProcess{
		cmd:        cmd,
		recordPath: recordPath,
		exitedDone: make(chan struct{}),
		stderrDone: make(chan struct{}),
	}
	ready := make(chan string, 1)
	go proc.drainStderr(pr, ready)
	go func() {
		proc.exitErr = cmd.Wait()
		_ = pw.Close()
		close(proc.exitedDone)
	}()
	t.Cleanup(proc.stop)

	select {
	case url := <-ready:
		proc.baseURL = url
	case <-proc.exitedDone:
		<-proc.stderrDone
		t.Fatalf("llmstub exited early (%v):\n%s", proc.exitErr, proc.stderrString())
	case <-time.After(ptyExitTimeout):
		t.Fatalf("timed out waiting for llmstub listen address:\n%s", proc.stderrString())
	}
	return proc
}

func (p *stubProcess) drainStderr(pipe io.ReadCloser, ready chan<- string) {
	defer close(p.stderrDone)
	defer func() { _ = pipe.Close() }()
	scanner := bufio.NewScanner(pipe)
	sent := false
	for scanner.Scan() {
		line := scanner.Text()
		p.mu.Lock()
		p.stderr.WriteString(line)
		p.stderr.WriteByte('\n')
		p.mu.Unlock()
		if !sent {
			if url, ok := strings.CutPrefix(line, "llmstub: serving "); ok {
				ready <- strings.TrimSpace(url)
				sent = true
			}
		}
	}
	if err := scanner.Err(); err != nil {
		p.mu.Lock()
		fmt.Fprintf(&p.stderr, "llmstub stderr scan: %v\n", err)
		p.mu.Unlock()
	}
}

func (p *stubProcess) stderrString() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stderr.String()
}

func (p *stubProcess) stop() {
	p.stopOnce.Do(func() {
		if p.cmd == nil || p.cmd.Process == nil {
			return
		}
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-p.exitedDone:
		case <-time.After(3 * time.Second):
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
			<-p.exitedDone
		}
		<-p.stderrDone
	})
}

func startPTYSession(t *testing.T, opts ptyLaunchOpts) *ptySession {
	t.Helper()
	homeDir := filepath.Join(t.TempDir(), "home")
	dalHome := filepath.Join(t.TempDir(), "dal")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	writePTYConfig(t, dalHome, opts.baseURL)

	cols, rows := int(opts.cols), int(opts.rows)
	em := cvt.NewEmulator(cols, rows)
	em.SetDefaultBackgroundColor(color.RGBA{R: 16, G: 15, B: 15, A: 255})

	envExtras := append([]string{
		"HOME=" + homeDir,
		"DAL_HOME=" + dalHome,
		"LOCAL_LLM_KEY=" + ptyStubKey,
		"TERM=" + opts.term,
		"COLORTERM=truecolor",
		"LANG=C.UTF-8",
	}, opts.extraEnv...)
	cmd := exec.Command(opts.bin.dal)
	cmd.Dir = opts.wsDir
	cmd.Env = cleanProcessEnv(envExtras)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: opts.rows, Cols: opts.cols})
	if err != nil {
		_ = em.Close()
		t.Fatalf("start dal in pty: %v", err)
	}

	s := &ptySession{
		cmd:         cmd,
		ptmx:        ptmx,
		em:          em,
		lastOutput:  time.Now(),
		changed:     make(chan struct{}, 1),
		ptyReadDone: make(chan struct{}),
		replyDone:   make(chan struct{}),
		exitedDone:  make(chan struct{}),
		cols:        cols,
		rows:        rows,
	}
	go func() {
		s.exitErr = cmd.Wait()
		close(s.exitedDone)
	}()
	go s.readPTYLoop()
	go s.replyPumpLoop()
	t.Cleanup(s.cleanup)
	return s
}

func writePTYConfig(t *testing.T, dalHome, baseURL string) {
	t.Helper()
	if err := os.MkdirAll(dalHome, 0o700); err != nil {
		t.Fatalf("mkdir dal home: %v", err)
	}
	cfg := fmt.Sprintf(
		"model = \"local/qwen-test\"\napproval = \"ask\"\nedit_style = \"apply_patch\"\ntheme = \"night\"\n\n"+
			"[providers.local]\nbase_url = %q\napi_key_env = \"LOCAL_LLM_KEY\"\n\n"+
			"[models.\"local/qwen-test\"]\ncontext_window = 32000\n",
		baseURL,
	)
	if err := os.WriteFile(filepath.Join(dalHome, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}
}

func cleanProcessEnv(extra []string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"NO_PROXY=127.0.0.1,localhost",
		"no_proxy=127.0.0.1,localhost",
	}
	if tmp := os.Getenv("TMPDIR"); tmp != "" {
		env = append(env, "TMPDIR="+tmp)
	}
	return append(env, extra...)
}

func (s *ptySession) readPTYLoop() {
	defer close(s.ptyReadDone)
	buf := make([]byte, 8192)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			s.mu.Lock()
			_, _ = s.raw.Write(chunk)
			s.lastOutput = time.Now()
			_, _ = s.em.Write(chunk)
			s.mu.Unlock()
			select {
			case s.changed <- struct{}{}:
			default:
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *ptySession) replyPumpLoop() {
	defer close(s.replyDone)
	buf := make([]byte, 256)
	ptmxAlive := true
	for {
		n, err := s.em.Read(buf)
		if n > 0 && ptmxAlive {
			s.writeMu.Lock()
			_, werr := s.ptmx.Write(buf[:n])
			s.writeMu.Unlock()
			if werr != nil {
				ptmxAlive = false
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *ptySession) sendInput(t *testing.T, data string) {
	t.Helper()
	s.writeMu.Lock()
	_, err := io.WriteString(s.ptmx, data)
	s.writeMu.Unlock()
	if err != nil {
		t.Fatalf("write PTY input %q: %v", data, err)
	}
}

func (s *ptySession) resize(t *testing.T, cols, rows uint16) {
	t.Helper()
	s.mu.Lock()
	s.cols, s.rows = int(cols), int(rows)
	s.em.Resize(int(cols), int(rows))
	s.mu.Unlock()
	if err := pty.Setsize(s.ptmx, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
		t.Fatalf("resize PTY to %dx%d: %v", cols, rows, err)
	}
}

func (s *ptySession) snapshot() (history, screen, raw string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.historyLocked(), s.em.String(), s.raw.String()
}

func (s *ptySession) rawString() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.raw.String()
}

func (s *ptySession) historyLocked() string {
	var b strings.Builder
	width := s.em.Width()
	for y := range s.em.ScrollbackLen() {
		for x := range width {
			if cell := s.em.ScrollbackCellAt(x, y); cell != nil {
				b.WriteString(cell.Content)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *ptySession) physicalRow(y int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var row strings.Builder
	for x := range s.em.Width() {
		if cell := s.em.CellAt(x, y); cell != nil {
			row.WriteString(cell.Content)
		}
	}
	return row.String()
}

func (s *ptySession) isAltScreen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.em.IsAltScreen()
}

func (s *ptySession) cursorPos() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pos := s.em.CursorPosition()
	return pos.X, pos.Y
}

func (s *ptySession) waitUntil(t *testing.T, what string, timeout time.Duration, ok func(history, screen, raw string) bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(25 * time.Millisecond)
	defer timer.Stop()
	for {
		history, screen, raw := s.snapshot()
		if ok(history, screen, raw) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s (alt=%v):\nhistory:\n%s\nscreen:\n%s", what, s.isAltScreen(), history, screen)
		}
		timer.Reset(25 * time.Millisecond)
		select {
		case <-s.changed:
		case <-timer.C:
		}
	}
}

func (s *ptySession) waitSettled(t *testing.T, quiet, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		s.mu.Lock()
		elapsed := time.Since(s.lastOutput)
		s.mu.Unlock()
		if elapsed >= quiet {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("PTY output never settled for %v within %v", quiet, timeout)
		}
		time.Sleep(min(quiet-elapsed, 20*time.Millisecond))
	}
}

func (s *ptySession) quitCleanly(t *testing.T) int {
	t.Helper()
	s.sendInput(t, "\x03")
	s.waitUntil(t, "exit confirmation hint", ptyExitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Ctrl+C again to exit")
	})
	s.sendInput(t, "\x03")
	return s.waitExit(t)
}

func (s *ptySession) waitExit(t *testing.T) int {
	t.Helper()
	select {
	case <-s.exitedDone:
		s.drainPTYAfterExit()
		s.closeIO()
		if s.exitErr == nil {
			return 0
		}
		if exitErr, ok := errors.AsType[*exec.ExitError](s.exitErr); ok {
			return exitErr.ExitCode()
		}
		t.Fatalf("wait dal process: %v", s.exitErr)
		return -1
	case <-time.After(ptyExitTimeout):
		history, screen, _ := s.snapshot()
		t.Fatalf("dal did not exit cleanly within %v:\nhistory:\n%s\nscreen:\n%s", ptyExitTimeout, history, screen)
		return -1
	}
}

func (s *ptySession) drainPTYAfterExit() {
	select {
	case <-s.ptyReadDone:
	case <-time.After(ptyLeakTimeout):
	}
}

func (s *ptySession) closeIO() {
	s.closeOnce.Do(func() {
		_ = s.ptmx.Close()
		<-s.ptyReadDone
		if closer, ok := s.em.InputPipe().(io.Closer); ok {
			_ = closer.Close()
		}
		<-s.replyDone
		_ = s.em.Close()
	})
}

func (s *ptySession) cleanup() {
	if s.cmd != nil && s.cmd.Process != nil {
		s.terminateProcess()
	}
	s.closeIO()
}

func (s *ptySession) terminateProcess() {
	select {
	case <-s.exitedDone:
		return
	default:
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-s.exitedDone:
		return
	case <-time.After(2 * time.Second):
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	<-s.exitedDone
}

func assertNoLeakedProcesses(t *testing.T, binDir string) {
	t.Helper()
	deadline := time.Now().Add(ptyLeakTimeout)
	for {
		leaked := findProcessesWithArg(t, binDir)
		if len(leaked) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("leaked child processes referencing %s:\n%s", binDir, strings.Join(leaked, "\n"))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func findProcessesWithArg(t *testing.T, needle string) []string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "ps", "-eo", "pid=,args=").Output()
	if err != nil {
		t.Fatalf("list processes via ps: %v", err)
	}
	selfPID := strconv.Itoa(os.Getpid())
	var leaked []string
	for line := range strings.SplitSeq(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || !strings.Contains(trimmed, needle) {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 0 || fields[0] == selfPID {
			continue
		}
		leaked = append(leaked, trimmed)
	}
	return leaked
}

func assertBinarySlashPaletteParity(t *testing.T, s *ptySession) {
	t.Helper()
	for _, cmd := range []string{"/btw", "/preset", "/usage", "/flow", "/agents", "/undo-files"} {
		s.sendInput(t, cmd)
		s.waitUntil(t, "slash palette "+cmd, ptyWaitTimeout, func(_, screen, _ string) bool {
			return strings.Contains(screen, "● "+cmd)
		})
		s.sendInput(t, "\x15")
		s.waitUntil(t, "cleared draft after "+cmd, ptyWaitTimeout, func(_, screen, _ string) bool {
			return !strings.Contains(screen, cmd)
		})
	}
}

type humanePTYEnv struct {
	session *ptySession
	server  *rpc.Conn
	pts     *os.File
	cancel  context.CancelFunc
}

func startHumanePTYSession(t *testing.T, cols, rows uint16) *humanePTYEnv {
	t.Helper()
	ws := newPTYWorkspace(t)
	ptmx, pts, err := pty.Open()
	if err != nil {
		t.Fatalf("open pty: %v", err)
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
		_ = ptmx.Close()
		_ = pts.Close()
		t.Fatalf("set pty size: %v", err)
	}
	em := cvt.NewEmulator(int(cols), int(rows))
	em.SetDefaultBackgroundColor(color.RGBA{R: 16, G: 15, B: 15, A: 255})
	s := &ptySession{
		ptmx:        ptmx,
		em:          em,
		lastOutput:  time.Now(),
		changed:     make(chan struct{}, 1),
		ptyReadDone: make(chan struct{}),
		replyDone:   make(chan struct{}),
		exitedDone:  make(chan struct{}),
		cols:        int(cols),
		rows:        int(rows),
	}
	go s.readPTYLoop()
	go s.replyPumpLoop()

	ctx, cancel := context.WithCancel(t.Context())
	clientPipe, serverPipe := net.Pipe()
	serverConn := rpc.NewConn(ctx, serverPipe, humanePTYRPCHandler(ws))
	go func() {
		defer close(s.exitedDone)
		_ = tui.Run(ctx, tui.Local(func(context.Context) (io.ReadWriteCloser, error) {
			return clientPipe, nil
		}), tui.Options{
			Input:  pts,
			Output: pts,
			Cwd:    ws,
			Width:  int(cols),
			Height: int(rows),
		})
	}()
	env := &humanePTYEnv{session: s, server: serverConn, pts: pts, cancel: cancel}
	t.Cleanup(env.close)
	s.waitUntil(t, "in-process PTY startup", ptyWaitTimeout, func(history, screen, _ string) bool {
		return strings.Contains(history+"\n"+screen, "dal") && strings.Contains(screen, "local/qwen-test")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	return env
}

func (e *humanePTYEnv) close() {
	e.cancel()
	_ = e.server.Close()
	select {
	case <-e.session.exitedDone:
	case <-time.After(ptyExitTimeout):
	}
	_ = e.pts.Close()
	e.session.closeIO()
}

func marshalPTYValue(v any) (jsontext.Value, error) {
	b, err := json.Marshal(v)
	return jsontext.Value(b), err
}

func humanePTYRPCHandler(ws string) rpc.Handler {
	return func(_ context.Context, method string, params jsontext.Value) (jsontext.Value, error) {
		switch method {
		case "initialize":
			return marshalPTYValue(rpc.InitializeResult{UserAgent: "dal/0.1-test", PlatformFamily: "unix"})
		case "dalgona/settings/read":
			return jsontext.Value(`{"settings":[{"key":"theme","value":"night"}]}`), nil
		case "dalgona/keywords/list":
			return jsontext.Value(`[{"word":"ultrathink"},{"word":"verify"}]`), nil
		case "model/list":
			return marshalPTYValue(rpc.ModelListResponse{Data: []rpc.Model{{ID: "local/qwen-test", DisplayName: "Qwen Test"}}})
		case "thread/start":
			return marshalPTYValue(rpc.ThreadStartResponse{
				Thread:         rpc.Thread{ID: "t-pty-1", Name: "pty-harness", Status: rpc.ThreadStatus{Type: "idle"}},
				Model:          "local/qwen-test",
				Cwd:            ws,
				ApprovalPolicy: "untrusted",
				Sandbox:        rpc.SandboxPolicy{Type: "workspaceWrite"},
			})
		default:
			return humanePTYFeatureHandler(method, params)
		}
	}
}

func humanePTYFeatureHandler(method string, params jsontext.Value) (jsontext.Value, error) {
	switch method {
	case rpc.MethodPresetList:
		return rpc.Marshal(rpc.PresetListResult{
			Active: "Balanced",
			Presets: []rpc.PresetItem{
				{Name: "Balanced", Default: "sonnet", Slow: "opus", Smol: "haiku", Active: true, Builtin: true},
				{Name: "Deep", Default: "opus", Slow: "opus", Smol: "sonnet", Builtin: true},
			},
		})
	case rpc.MethodPresetSet:
		return jsontext.Value(`{}`), nil
	case rpc.MethodUsageRead:
		return rpc.Marshal(rpc.UsageReadResult{
			ReservePct: 10, TotalCostUSD: "8.50", ThreadCostUSD: "0.45",
			Models: []rpc.ModelSpendRow{{Provider: "anthropic", Model: "sonnet", InputTokens: 500, OutputTokens: 120, CostUSD: "0.45"}},
			Quotas: []rpc.ProviderQuotaSnapshot{
				{Provider: "anthropic", Status: "ok", UsedPct: 40, Remaining: "60% left"},
				{Provider: "openai", Status: "unavailable"},
			},
		})
	case rpc.MethodFlowQuery:
		return rpc.Marshal(rpc.FlowQueryResult{
			Symbols:   []string{"VerifyToken"},
			Updated:   []rpc.FlowCaller{{Path: "auth/handler.go", Line: 42, Symbol: "Login", Updated: true}},
			Untouched: []rpc.FlowCaller{{Path: "api/guard.go", Line: 19, Symbol: "Guard", Updated: false}},
		})
	case rpc.MethodTopologyRead:
		return rpc.Marshal(rpc.TopologyReadResult{
			Recipe: "diamond-2", ActiveCount: 1, DoneCount: 1, D2Source: "coord -> auth",
			Nodes: []rpc.TopologyNode{
				{ID: "auth", Label: "auth", Role: "worker", State: "running", Summary: "Editing oauth"},
				{ID: "tui", Label: "tui", Role: "worker", State: "done", Summary: "Ready"},
			},
			Edges: []rpc.TopologyEdge{{From: "coord", To: "auth", Kind: "owns"}},
		})
	default:
		return humanePTYModalHandler(method, params)
	}
}

func humanePTYModalHandler(method string, params jsontext.Value) (jsontext.Value, error) {
	switch method {
	case rpc.MethodBtwAsk:
		return rpc.Marshal(rpc.BtwAskResult{Answer: "Lock conn before state.", Model: "claude-haiku"})
	case rpc.MethodUndoFiles:
		return rpc.Marshal(rpc.UndoFilesResult{
			TurnID: "turn-9",
			Files:  []rpc.UndoFileEntry{{Path: "main.go", RestoredSHA: "deadbeef1234"}},
		})
	case rpc.MethodBugBundle:
		var p rpc.BugBundleParams
		_ = json.Unmarshal(params, &p)
		return rpc.Marshal(rpc.BugBundleResult{BundlePath: "/tmp/dal-bug-e2e.tgz", IssueURL: "https://github.com/example/dal/issues/7", RedactedCount: 3})
	case "dalgona/mcp/health":
		return jsontext.Value(`{"version":"v1","servers":[{"name":"docs","source":"user","enabled":true,"editable":true,"healthy":true,"runtimeStatus":"connected","authStatus":"ok","toolCount":1}]}`), nil
	case "dalgona/mcp/toggle":
		return jsontext.Value(`{"name":"docs","enabled":false,"version":"v2","runtimeStatus":"disabled","restartRequired":false}`), nil
	case "dalgona/mcp/reconnect":
		return jsontext.Value(`{"version":"v2","reconnected":["docs"],"restartRequired":[],"servers":[{"name":"docs","source":"user","enabled":true,"editable":true,"healthy":true,"runtimeStatus":"connected","authStatus":"ok","toolCount":1}]}`), nil
	case rpc.MethodMCPStatusList:
		return marshalPTYValue(rpc.MCPStatusListResult{
			ConfigVersion: "v1",
			Data:          []rpc.MCPServerRuntime{{Name: "docs", Source: "user", AuthStatus: "ok", RuntimeStatus: "connected", Tools: map[string]rpc.MCPTool{"search": {Name: "search"}}}},
		})
	default:
		return jsontext.Value(`{}`), nil
	}
}

func ptyDockRowCount(s *ptySession) int {
	for y := s.rows - 1; y >= 0; y-- {
		row := strings.TrimSpace(s.physicalRow(y))
		if strings.HasPrefix(row, "────") {
			return s.rows - y
		}
	}
	return 0
}

func ptyTranscriptAboveDock(s *ptySession) string {
	history, _, _ := s.snapshot()
	hairline := s.rows
	for y := s.rows - 1; y >= 0; y-- {
		if strings.HasPrefix(strings.TrimSpace(s.physicalRow(y)), "────") {
			hairline = y
			break
		}
	}
	var above strings.Builder
	above.WriteString(history)
	for y := range hairline {
		above.WriteString(strings.TrimRight(s.physicalRow(y), " "))
		above.WriteByte('\n')
	}
	return strings.TrimRight(above.String(), "\n")
}

func assertPTYSlashPanels(t *testing.T, s *ptySession) {
	t.Helper()
	cases := []struct {
		cmd     string
		want    []string
		armWait bool
	}{
		{"/preset ", []string{"Choose a preset", "Balanced (active)", "Deep"}, false},
		{"/usage ", []string{"Usage & Quotas", "Thread $0.45", "unavailable"}, false},
		{"/flow VerifyToken", []string{"Caller flow (1-hop)", "Untouched (1)", "Updated (1)"}, false},
		{"/undo-files", []string{"Restore 1 file from last turn?", "main.go · deadbeef"}, true},
		{"/bug dock test", []string{"Tier 1 · Redacted local bundle ready", "/tmp/dal-bug-e2e.tgz"}, false},
		{"/mcp", []string{"MCP servers", "docs · connected"}, false},
		{"/keywords", []string{"Magic keywords", "ultrathink"}, false},
	}
	for _, tc := range cases {
		s.sendInput(t, tc.cmd+"\r")
		s.waitUntil(t, "panel "+tc.cmd, ptyWaitTimeout, func(_, screen, _ string) bool {
			for _, w := range tc.want {
				if !strings.Contains(screen, w) {
					return false
				}
			}
			return true
		})
		if tc.armWait {
			time.Sleep(550 * time.Millisecond)
		}
		s.sendInput(t, "\x1b")
		s.waitUntil(t, "closed "+tc.cmd, ptyWaitTimeout, func(_, screen, _ string) bool {
			return !strings.Contains(screen, tc.want[0])
		})
	}
	s.sendInput(t, "/agents\r")
	s.waitUntil(t, "agents panel", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Agents & Topology") && strings.Contains(screen, "diamond-2")
	})
	s.sendInput(t, "o")
	s.waitUntil(t, "topology review alt-screen", ptyWaitTimeout, func(_, screen, _ string) bool {
		return s.isAltScreen() && strings.Contains(screen, "Review · Topology") && strings.Contains(screen, "[Working] auth")
	})
	s.sendInput(t, "q\x1b")
	s.waitUntil(t, "agents panel closed", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !s.isAltScreen() && !strings.Contains(screen, "Agents & Topology")
	})
}

func assertPTYSubagentDock(t *testing.T, env *humanePTYEnv) {
	t.Helper()
	s := env.session
	notify := func(method string, payload any) {
		if err := env.server.Notify(method, payload); err != nil {
			t.Fatalf("notify %s: %v", method, err)
		}
	}
	notify("turn/started", rpc.TurnStartedNotification{
		ThreadID: "t-pty-1", Turn: rpc.Turn{ID: "turn-1", Status: "inProgress"},
	})
	notify("item/completed", rpc.ItemCompletedNotification{
		ThreadID: "t-pty-1", TurnID: "turn-1",
		Item: rpc.Item{Type: "agentMessage", ID: "msg-1", Status: "completed", Text: "Immutable baseline transcript row."},
	})
	s.waitUntil(t, "committed transcript row", ptyWaitTimeout, func(history, screen, _ string) bool {
		return strings.Contains(history+"\n"+screen, "Immutable baseline transcript row.")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)

	idleDock := ptyDockRowCount(s)
	if idleDock != 4 {
		t.Fatalf("idle PTY dock height = %d, want 4", idleDock)
	}
	notify("item/started", rpc.ItemStartedNotification{
		ThreadID: "t-pty-1", TurnID: "turn-1",
		Item: rpc.Item{Type: "dynamicToolCall", ID: "sub-1", Tool: "task", Status: "inProgress", Arguments: jsontext.Value(`{"prompt":"auth"}`)},
	})
	s.waitUntil(t, "fixed-slot subagent capsule (1 working)", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Agents · 0 waiting · 1 working")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	if got := ptyDockRowCount(s); got != idleDock {
		t.Fatalf("active subagent PTY dock height = %d, want zero-jitter %d", got, idleDock)
	}

	notify("dalgona/topology/updated", struct {
		ThreadID    string             `json:"threadId"`
		ActiveCount int                `json:"activeCount"`
		Nodes       []rpc.TopologyNode `json:"nodes"`
	}{
		ThreadID:    "t-pty-1",
		ActiveCount: 2,
		Nodes: []rpc.TopologyNode{
			{ID: "auth", Label: "auth", State: "running", Summary: "Editing oauth.go"},
			{ID: "test", Label: "test", State: "running", Summary: "Running go test"},
		},
	})
	s.waitUntil(t, "batched 2 active subagent capsule", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Agents · 0 waiting · 2 working")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	if got := ptyDockRowCount(s); got != idleDock {
		t.Fatalf("subagent PTY dock height drifted to %d, want fixed %d", got, idleDock)
	}

	notify("turn/completed", rpc.TurnCompletedNotification{
		ThreadID: "t-pty-1", Turn: rpc.Turn{ID: "turn-1", Status: "completed"},
	})
	s.waitUntil(t, "subagent capsule cleared on turn end", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !strings.Contains(screen, "Agents ·") && ptyDockRowCount(s) == idleDock
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
}

func assertPTYBtwZeroMutation(t *testing.T, s *ptySession) {
	t.Helper()
	transcriptBefore := ptyTranscriptAboveDock(s)
	s.sendInput(t, "/btw explain lock order\r")
	s.waitUntil(t, "/btw modal answer", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Side question (/btw)") && strings.Contains(screen, "Lock conn before state.")
	})
	s.sendInput(t, "\x1b")
	s.waitUntil(t, "/btw modal closed", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !strings.Contains(screen, "Side question (/btw)")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)

	transcriptAfter := ptyTranscriptAboveDock(s)
	if strings.Contains(transcriptAfter, "Lock conn before state.") || strings.Contains(transcriptAfter, "explain lock order") {
		t.Fatalf("/btw leaked into PTY transcript:\n%s", transcriptAfter)
	}
	if transcriptAfter != transcriptBefore {
		t.Fatalf("/btw mutated PTY transcript above dock:\nbefore:\n%s\nafter:\n%s", transcriptBefore, transcriptAfter)
	}
}

func TestTUIPTYHumaneHarness(t *testing.T) {
	env := startHumanePTYSession(t, 120, 36)
	assertPTYSubagentDock(t, env)
	assertPTYBtwZeroMutation(t, env.session)
	assertPTYSlashPanels(t, env.session)
}
