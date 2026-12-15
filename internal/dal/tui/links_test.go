package tui

import (
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const linkPrefix = "\x1b]8;;"

func linkFixture(t *testing.T, name string) model {
	t.Helper()
	var m model
	m.screen.width = 81
	m.screen.env = []string{"TERM=xterm"}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.thread.cwd = root
	if err := os.WriteFile(filepath.Join(root, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return m
}

func drainLinks(m *model) []string {
	var rows []string
	for len(m.out.pending) != 0 {
		rows = append(rows, m.takeChunk(2)...)
	}
	return rows
}

func printLinks(m *model, line string) string {
	m.queueRows([]string{line})
	return strings.Join(drainLinks(m), "")
}

func TestRemoteMachinePathStaysPlain(t *testing.T) {
	m := linkFixture(t, "go.mod")
	if !strings.Contains(printLinks(&m, "./go.mod"), linkPrefix+"file://") {
		t.Fatal("local go.mod did not link")
	}
	m.conn.remote = "box"
	if got := printLinks(&m, "./go.mod"); got != "./go.mod" {
		t.Fatalf("remote file linked: %q", got)
	}
}

func TestQueuedRowKeepsItsThreadRoot(t *testing.T) {
	a, b := linkFixture(t, "a.txt"), linkFixture(t, "a.txt")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	want := url.URL{Scheme: "file", Host: host, Path: filepath.ToSlash(filepath.Join(a.thread.cwd, "a.txt"))}
	a.queueRows([]string{"./a.txt"})
	a.out.held = []heldCommit{{key: "wait", waiting: true}}
	a.queueRows([]string{"./a.txt"})
	a.thread.cwd = b.thread.cwd
	a.applyRendered(renderedMsg{key: "wait"})
	if got := strings.Join(drainLinks(&a), ""); strings.Count(got, linkPrefix+want.String()) != 2 {
		t.Fatalf("missing originating target %s in %q", want.String(), got)
	}
}

func TestPathOutsideWorkspaceStaysPlain(t *testing.T) {
	m, other := linkFixture(t, "inside"), linkFixture(t, "outside")
	outside := filepath.Join(other.thread.cwd, "outside")
	if err := os.Symlink(outside, filepath.Join(m.thread.cwd, "escape")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(printLinks(&m, filepath.Join(m.thread.cwd, "inside")), linkPrefix) {
		t.Fatal("inside absolute path did not link")
	}
	for _, path := range []string{outside, "./escape", "~/inside", "./inside:2", "[file](./inside)"} {
		if got := printLinks(&m, path); got != path {
			t.Fatalf("unexpected target: %q", got)
		}
	}
}

func TestSSHTerminalLeavesPathsPlain(t *testing.T) {
	m := linkFixture(t, "a")
	for _, key := range []string{"SSH_CONNECTION", "SSH_TTY"} {
		m.screen.env = []string{key + "=remote"}
		got := printLinks(&m, "./a https://example.org")
		if !strings.HasPrefix(got, "./a "+linkPrefix+"https://example.org") {
			t.Fatalf("%s mixed row: %q", key, got)
		}
	}
}

func TestLongURLPrintsPlain(t *testing.T) {
	var m model
	for _, size := range []int{1024, 1025, 32768} {
		line := "https://x/" + strings.Repeat("a", size-10)
		m.screen.width = 81
		if size < 32768 {
			m.screen.width = 1100
		}
		m.queueRows([]string{line})
		got := drainLinks(&m)
		if size == 1024 && !strings.Contains(got[0], linkPrefix+line) {
			t.Fatal("1024-byte URL did not link")
		}
		if size > 1024 && !slices.Equal(got, m.screen.wrap(line, m.screen.width-1)) {
			t.Fatalf("annotated %d-byte URL", size)
		}
	}
}

func TestLinkBytesStayWithinBudget(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 8))
	for width := 10; width <= 120; width++ {
		var m model
		m.screen.width = width + 1
		first := "http://first.example/"
		line := first + strings.Repeat(" https://example.org/"+strings.Repeat("x", rng.IntN(80)), 160)
		got := printLinks(&m, line)
		if extra := len(got) - len(ansi.Strip(got)); extra > 4096 || !strings.HasPrefix(got, linkPrefix+first) {
			t.Fatalf("width %d: overhead %d, expected first target within budget", width, extra)
		}
	}
}

func TestLinkRowsKeepPlainTextAndWidth(t *testing.T) {
	const target = "https://example.org/abcdef0123456789"
	for width := 10; width <= 120; width++ {
		var m model
		m.screen.width = width + 1
		line := "界  \x1b[31m" + target + "\x1b[0m  " + target + " end"
		plain := m.screen.wrap(line, width)
		m.queueRows([]string{line})
		got := drainLinks(&m)
		if len(got) != len(plain) || strings.Count(strings.Join(got, ""), linkPrefix+target) < 2 {
			t.Fatalf("width %d missing linked rows: %q", width, got)
		}
		for i, row := range got {
			if ansi.Strip(row) != ansi.Strip(plain[i]) || ansi.StringWidth(row) != ansi.StringWidth(plain[i]) || strings.Count(row, linkPrefix+target) != strings.Count(row, ansi.ResetHyperlink()) {
				t.Fatalf("width %d: %q became %q", width, plain[i], row)
			}
		}
	}
}

func TestQueuedLinkNarrowsBetweenChunks(t *testing.T) {
	name := strings.Repeat("abcdefghijklmnop", 12) + ".go"
	m := linkFixture(t, name)
	path := filepath.Join(m.thread.cwd, name)
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	target := url.URL{Scheme: "file", Host: host, Path: filepath.ToSlash(path)}
	open := ansi.SetHyperlink(target.String())
	line := "./" + name
	m.queueRows([]string{line, "next"})
	first := m.takeChunk(1)
	if len(first) != 1 || first[0] != open+line[:80]+ansi.ResetHyperlink() {
		t.Fatalf("first chunk = %q, want the first 80 linked cells", first)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.screen.width = 41
	for pos := 80; pos < len(line); pos += 40 {
		chunk := m.takeChunk(1)
		want := line[pos:min(pos+40, len(line))]
		if len(chunk) != 1 || chunk[0] != open+want+ansi.ResetHyperlink() {
			t.Fatalf("chunk at %d = %q, want %q linked to %s", pos, chunk, want, target.String())
		}
	}
	if rest := drainLinks(&m); !slices.Equal(rest, []string{"next"}) {
		t.Fatalf("remaining rows = %q, want only the next line", rest)
	}
}

func TestQueuedBlankLinesSurviveNarrowing(t *testing.T) {
	var m model
	m.screen.width = 81
	m.queueRows([]string{"first\n\n\nlast", "next"})
	got := m.takeChunk(1)
	m.screen.width = 41
	got = append(got, drainLinks(&m)...)
	if want := []string{"first", "", "", "last", "next"}; !slices.Equal(got, want) {
		t.Fatalf("resized rows = %q, want %q", got, want)
	}
}

func TestQueuedLinkKeepsByteBudgetAfterResize(t *testing.T) {
	var m model
	m.screen.width = 81
	line := "https://example.org/" + strings.Repeat("abcdefghijklmnop", 25)
	m.queueRows([]string{line})
	first := m.takeChunk(1)
	m.screen.width = 41
	got := strings.Join(first, "") + strings.Join(drainLinks(&m), "")
	if !strings.HasPrefix(got, linkPrefix+line) || ansi.Strip(got) != line || len(got)-len(line) > 4096 {
		t.Fatalf("resized link lost text, lost its initial target or exceeded the byte budget: %q", got)
	}
}

func TestQueuedLinkBudgetRestartsAtHardBreak(t *testing.T) {
	var m model
	m.screen.width = 81
	long := "https://example.org/" + strings.Repeat("abcdefghijklmnop", 25)
	const next = "https://example.org/next"
	m.queueRows([]string{long + "\n\n" + next})
	rows := m.takeChunk(1)
	m.screen.width = 41
	rows = append(rows, drainLinks(&m)...)
	want := ansi.SetHyperlink(next) + next + ansi.ResetHyperlink()
	if len(rows) < 3 || rows[len(rows)-2] != "" || rows[len(rows)-1] != want {
		t.Fatalf("expected a blank line and an independent linked row, got %q", rows)
	}
}

func TestMissingPathStaysPlain(t *testing.T) {
	m := linkFixture(t, "file")
	if !strings.Contains(printLinks(&m, "./file"), linkPrefix) {
		t.Fatal("regular file did not link")
	}
	if err := os.Remove(filepath.Join(m.thread.cwd, "file")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"./file", "./"} {
		if got := printLinks(&m, path); got != path {
			t.Fatalf("non-file linked: %q", got)
		}
	}
}

func TestModelTextCannotOpenLink(t *testing.T) {
	m := rowModel(t, 80)
	m.queueRows(m.renderItem(rpc.Item{Type: "agentMessage", Text: "reply \x1b]8;;evil\x1b\\visible"}, verbosityMedium))
	got := strings.Join(drainLinks(&m), "")
	if !strings.Contains(got, "visible") || strings.Contains(got, linkPrefix+"evil") {
		t.Fatalf("unsafe reply: %q", got)
	}
}

func TestLinkCandidatesReadNativePathForms(t *testing.T) {
	cases := []struct {
		line, want string
		web        bool
	}{
		{`see C:\dir\file.go now`, `C:\dir\file.go`, false},
		{`see c:/dir/file.go`, `c:/dir/file.go`, false},
		{`.\dir\file.go`, `.\dir\file.go`, false},
		{`..\file.go`, `..\file.go`, false},
		{`open ./a/b`, `./a/b`, false},
		{`https://example.com/C:/x.`, `https://example.com/C:/x`, true},
		{`C:\dir\file.go:12`, ``, false},
		{`\\server\share\file.go`, ``, false},
		{`//server/share/file.go`, ``, false},
		{`x://host/path`, ``, false},
		{`file:///C:/dir/file.go`, ``, false},
		{`AB:\dir\file.go`, ``, false},
	}
	for _, c := range cases {
		found := linkCandidates(c.line)
		if c.want == "" {
			if len(found) != 0 {
				t.Errorf("%q linked %q", c.line, c.line[found[0].start:found[0].end])
			}
			continue
		}
		if len(found) != 1 || c.line[found[0].start:found[0].end] != c.want || found[0].web != c.web {
			t.Errorf("%q = %+v, want %q web=%v", c.line, found, c.want, c.web)
		}
	}
}
