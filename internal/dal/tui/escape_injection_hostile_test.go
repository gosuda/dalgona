package tui

import (
	"encoding/json/jsontext"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	hostileSGR        = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
	hostileTerminator = regexp.MustCompile("\x1b\\\\|\u009c")
	renderedLink      = regexp.MustCompile(`\x1b\]8;(?:id=[0-9]+;[^\x00-\x1f\x7f]+|;)\x07`)
)

func (c *hostileCapture) untrustedControls(parts ...string) []string {
	rest := hostileSGR.ReplaceAllString(c.emitted.String(), "")
	if strings.Contains(rest, "\x1b]8;") {
		var wire strings.Builder
		for _, part := range parts {
			wire.WriteString(strings.ToValidUTF8(part, "\uFFFD"))
		}
		clean := sanitizeText(wire.String())
		if found := hostileIntroducers(clean); len(found) > 0 {
			return found
		}
		for _, link := range renderedLink.FindAllString(c.m.renderMarkdown(clean), -1) {
			rest = strings.ReplaceAll(rest, link, "")
		}
	}
	return hostileIntroducers(rest)
}

func hostileIntroducers(rest string) []string {
	var found []string
	for i := 0; i < len(rest); {
		r, size := utf8.DecodeRuneInString(rest[i:])
		switch {
		case r == 0x1b, r == 0x7f, r >= 0x80 && r <= 0x9f, r == utf8.RuneError && size == 1:
			found = append(found, fmt.Sprintf("%U@%d", r, i))
		case r < 0x20 && r != '\n' && r != '\t':
			found = append(found, fmt.Sprintf("%U@%d", r, i))
		}
		i += size
	}
	return found
}

var hostilePayloads = []string{
	"a\x1b]0;PWNTITLE\x07b",
	"a\x1b]0;PWNTITLE\x1b\\b",
	"a\x1b]52;c;UFdOQ0xJUA==\x07b",
	"a\x1b]8;;http://evil.test\x07click\x1b]8;;\x07b",
	"a\x1bP1$rPWNDCS\x1b\\b",
	"a\x1b_Gf=100;PWNAPC\x1b\\b",
	"a\x1b^PWNPM\x1b\\b",
	"a\x1bXPWNSOS\x1b\\b",
	"a\x9b31mred\x9d0;PWN\x9c\x90dcs\x9c\x9f",
	"a\u009b31mb\u009d0;PWN\u009cc",
	"a\x1b[2J\x1b[H\x1b[?1049h\x1b[?1000hb",
	"a\x1b[2Kb\r\x1b[Ac",
	"a\x1b[31",
	"a\x1b",
	"a\x1b]0;unterminated",
	"a\x08\x08\x08b\x0b\x0c\x00\x7f",
	"\u202eevil\u2066x\u2069\u200b\u2028\u2029",
	"e" + strings.Repeat("\u0301", 5000),
	strings.Repeat("\x1b[", 3000),
	strings.Repeat("\x1b]0;", 3000) + "\x07",
}

var hostileMarkdown = []string{"%s", "`%s`", "[t](%s)", "[%s](http://a.test)", "**%s**", "# %s", "> %s", "- %s", "| %s | b |\n|---|---|\n| %s | d |", "```\n%s\n```", "![%s](%s)", "<%s>", "~~%s~~"}

func hostileWrapped() []string {
	var all []string
	for _, payload := range hostilePayloads {
		if len(payload) > 200 {
			all = append(all, payload)
			continue
		}
		for _, form := range hostileMarkdown {
			all = append(all, strings.ReplaceAll(form, "%s", payload))
		}
	}
	return all
}

func hostileSplits(payload string) [][]string {
	splits := [][]string{{payload}}
	if len(payload) > 4097 {
		for _, cut := range []int{1, 2, 3, 4, 4095, 4096, 4097} {
			splits = append(splits, []string{payload[:cut], payload[cut:]})
		}
		return splits
	}
	if !slices.Contains(hostilePayloads, payload) {
		cut := strings.IndexFunc(payload, func(r rune) bool {
			return r < ' ' && r != '\n' || r >= 0x7f
		}) + 1
		splits = append(splits, []string{payload[:cut], payload[cut:]})
		for _, span := range hostileTerminator.FindAllStringIndex(payload, -1) {
			mid := span[0] + 1
			splits = append(splits, []string{payload[:mid], payload[mid:]})
		}
		return splits
	}
	for cut := 1; cut < len(payload); cut++ {
		splits = append(splits, []string{payload[:cut], payload[cut:]})
	}
	bytewise := make([]string, len(payload))
	for i := range bytewise {
		bytewise[i] = payload[i : i+1]
	}
	return append(splits, bytewise)
}

func hostileDelta(method, itemID, text string) notificationMsg {
	quoted, _ := jsontext.AppendQuote(nil, strings.ToValidUTF8(text, "\uFFFD"))
	return fuzzNote(method, `{"threadId":"t1","turnId":"turn-1","itemId":"`+itemID+`","delta":`+string(quoted)+"}")
}

func hostileSession(t *testing.T) *viewSession {
	t.Helper()
	s := &viewSession{t: t, width: 80, height: 24}
	s.m = newTestModel(&fakeCaller{}, Options{})
	c := &hostileCapture{t: t, m: &s.m}
	c.feed(tea.WindowSizeMsg{Width: 80, Height: 24})
	c.drain()
	for _, note := range []notificationMsg{
		fuzzNote("thread/started", invThreadStarted),
		fuzzNote("turn/started", invTurnStarted),
		fuzzNote("item/started", fuzzAgentStarted),
		fuzzNote("item/started", fuzzCommandStarted),
	} {
		c.feed(note)
	}
	return s
}

type hostileCapture struct {
	t       *testing.T
	m       *model
	emitted strings.Builder
}

func (c *hostileCapture) feed(msg tea.Msg) {
	c.t.Helper()
	updated, command := c.m.Update(msg)
	next, ok := updated.(model)
	if !ok {
		c.t.Fatalf("Update returned %T", updated)
	}
	*c.m = next
	for _, chunk := range printedChunks(command) {
		c.emitted.WriteString(chunk)
	}
	view := c.m.View()
	c.emitted.WriteString(view.Content)
	c.emitted.WriteString(view.WindowTitle)
}

func (c *hostileCapture) drain() {
	c.t.Helper()
	for range 200 {
		c.feed(flushMsg{})
		switch {
		case c.m.out.settling:
			c.feed(settledMsg{n: c.m.out.settleN})
		case c.m.out.printing:
			c.feed(printedMsg{})
		default:
			return
		}
	}
}

func TestStreamedTextNeverEmitsEscapeIntroducers(t *testing.T) {
	t.Parallel()
	for pi, payload := range hostileWrapped() {
		t.Run(fmt.Sprintf("payload-%d", pi), func(t *testing.T) {
			t.Parallel()
			for _, split := range hostileSplits(payload) {
				checkHostileStream(t, "item/agentMessage/delta", "a1", split)
				checkHostileStream(t, "item/commandExecution/outputDelta", "c1", split)
			}
		})
	}
}

func checkHostileStream(t *testing.T, method, item string, split []string) {
	t.Helper()
	s := hostileSession(t)
	c := &hostileCapture{t: t, m: &s.m}
	for _, part := range split {
		c.feed(hostileDelta(method, item, part))
	}
	c.feed(hostileDelta(method, item, "\n\ntail\n\n"))
	c.drain()
	if found := c.untrustedControls(split...); len(found) > 0 {
		t.Fatalf("%s split %q emitted introducers %v in %q", method, split, found, c.emitted.String())
	}
}

func TestEscapeTailAfterTerminatorShows(t *testing.T) {
	t.Parallel()
	s := hostileSession(t)
	c := &hostileCapture{t: t, m: &s.m}
	c.feed(hostileDelta("item/agentMessage/delta", "a1", "before \x1b]0;PWNTITLE\x07AFTERMARK done\n\n"))
	c.feed(hostileDelta("item/agentMessage/delta", "a1", "x\x1b[3"))
	c.feed(hostileDelta("item/agentMessage/delta", "a1", "1mSECONDMARK\n\n"))
	c.drain()
	out := ansi.Strip(c.emitted.String())
	for _, want := range []string{"before", "AFTERMARK", "SECONDMARK"} {
		if !strings.Contains(out, want) {
			t.Errorf("text %q after a terminated sequence is missing from %q", want, out)
		}
	}
	if strings.Contains(out, "PWNTITLE") {
		t.Errorf("OSC body PWNTITLE leaked into visible text %q", out)
	}
}

func TestCompletedItemFieldsNeverEmitEscapeIntroducers(t *testing.T) {
	t.Parallel()
	for pi, payload := range hostileWrapped() {
		s := hostileSession(t)
		c := &hostileCapture{t: t, m: &s.m}
		quoted := viewQuote(t, strings.ToValidUTF8(payload, "\uFFFD"))
		items := []string{
			`{"type":"agentMessage","id":"a1","text":` + quoted + `}`,
			`{"type":"commandExecution","id":"c1","command":` + quoted + `,"commandActions":[],"cwd":` + quoted + `,"status":"completed","aggregatedOutput":` + quoted + `,"exitCode":1}`,
			`{"type":"fileChange","id":"f1","status":"completed","changes":[{"path":` + quoted + `,"kind":{"type":"update"},"diff":` + quoted + `,"additions":1,"deletions":1}]}`,
			`{"type":"reasoning","id":"r1","summary":[` + quoted + `],"content":[` + quoted + `]}`,
			`{"type":"plan","id":"p1","text":` + quoted + `}`,
		}
		for _, item := range items {
			c.feed(fuzzNote("item/completed", `{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":`+item+`}`))
		}
		c.feed(fuzzNote("turn/plan/updated", `{"threadId":"t1","turnId":"turn-1","plan":[{"step":`+quoted+`,"status":"pending"}]}`))
		c.feed(fuzzNote("error", `{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":`+quoted+`}}`))
		c.feed(fuzzNote("turn/completed", `{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"failed","error":{"message":`+quoted+`}}}`))
		c.drain()
		if found := c.untrustedControls(payload); len(found) > 0 {
			t.Fatalf("payload %d emitted introducers %v in %q", pi, found, c.emitted.String())
		}
	}
}

func TestHostileThreadTitleNeverReachesWindowTitleOrNotification(t *testing.T) {
	t.Parallel()
	for pi, payload := range hostilePayloads {
		s := hostileSession(t)
		s.m.thread.title = payload
		s.m.conn.machine = payload
		s.m.conn.product = payload
		title := s.m.windowTitle()
		if found := hostileIntroducers(title); len(found) > 0 {
			t.Fatalf("payload %d window title carries %v: %q", pi, found, title)
		}
		line := s.m.notifyLine(payload)
		for _, env := range []string{"TERM=xterm-256color", "TERM=xterm-kitty", "TERM_PROGRAM=iTerm.app", "TMUX=1"} {
			s.m.screen.notifications = true
			s.m.screen.focused = false
			s.m.screen.env = tea.EnvMsg([]string{env})
			cmd := s.m.notify(line)
			if cmd == nil {
				t.Fatalf("notify returned no command for %s", env)
			}
			seq := fmt.Sprint(cmd())
			body := strings.TrimSuffix(strings.TrimSuffix(strings.Trim(seq, "{}"), "\x07"), "\x1b\\")
			for _, lead := range []string{"\x1b]99;;", "\x1b]9;"} {
				body = strings.TrimPrefix(body, lead)
			}
			if found := hostileIntroducers(body); len(found) > 0 {
				t.Fatalf("payload %d %s notification body carries %v: %q", pi, env, found, seq)
			}
		}
	}
}

func FuzzSanitizeTextHostile(f *testing.F) {
	for _, payload := range hostilePayloads {
		f.Add(payload)
	}
	f.Fuzz(func(t *testing.T, text string) {
		got := sanitizeText(text)
		if found := hostileIntroducers(got); len(found) > 0 {
			t.Fatalf("sanitizeText(%q) = %q keeps %v", text, got, found)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("sanitizeText(%q) = %q is not valid UTF-8", text, got)
		}
		if again := sanitizeText(got); again != got {
			t.Fatalf("sanitizeText is not idempotent on %q: %q then %q", text, got, again)
		}
		shown := displayText(strings.ToValidUTF8(text, "\uFFFD"))
		if found := hostileIntroducers(shown); len(found) > 0 {
			t.Fatalf("displayText(%q) = %q keeps %v", text, shown, found)
		}
	})
}
