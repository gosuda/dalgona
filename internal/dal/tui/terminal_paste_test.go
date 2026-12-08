package tui

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

type chunkReader struct {
	data  []byte
	sizes []byte
	reads int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := 1
	if len(c.sizes) > 0 {
		n += int(c.sizes[c.reads%len(c.sizes)])
	}
	c.reads++
	n = copy(p, c.data[:min(n, len(c.data))])
	c.data = c.data[n:]
	return n, nil
}

func readPastes(t *testing.T, stream []byte, sizes []byte) (string, []tea.Msg) {
	t.Helper()
	r := &terminalPasteReader{source: &chunkReader{data: stream, sizes: sizes}}
	var out bytes.Buffer
	buf := make([]byte, 64)
	for {
		n, err := r.Read(buf)
		out.Write(buf[:n])
		if errors.Is(err, io.EOF) {
			return out.String(), r.ready
		}
		if err != nil {
			t.Fatalf("read: %v", err)
		}
	}
}

func FuzzTerminalPasteReaderKeepsEachPasteWhole(f *testing.F) {
	f.Add("ab", "one\r\ntwo", []byte{0})
	f.Add("\x1b[A", "\x1b[31mred\x1b[0m\x1b]0;t\x07 \x1b[20", []byte{3, 0, 7})
	f.Add("\x1b", "\x1b[200~nested \u1100\u1161 e\u0301", []byte{5, 1})
	f.Add("\x1b[20", "\x1b\x1b[201", []byte{63})
	f.Fuzz(func(t *testing.T, keys, body string, sizes []byte) {
		if strings.Contains(body, pasteEndMarker) || strings.Contains(keys, pasteStartMarker) {
			return
		}
		stream := keys + pasteStartMarker + body + pasteEndMarker + keys
		out, ready := readPastes(t, []byte(stream), sizes)
		if want := keys + pasteStartMarker + pasteEndMarker + keys; out != want {
			t.Fatalf("passed %q to the key parser, want %q", out, want)
		}
		if len(ready) != 1 || ready[0] != (tea.PasteMsg{Content: body}) {
			t.Fatalf("pastes %#v, want one paste of %q", ready, body)
		}
	})
}

func TestTerminalPasteReaderRefusesAPasteOverTheLimitWhole(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		size int
		want tea.Msg
	}{
		{size: pasteLimit, want: tea.PasteMsg{Content: strings.Repeat("x", pasteLimit)}},
		{size: pasteLimit + 1, want: terminalPasteRefused{}},
	} {
		body := strings.Repeat("x", test.size)
		_, ready := readPastes(t, []byte(pasteStartMarker+body+pasteEndMarker+pasteStartMarker+"ok"+pasteEndMarker), []byte{200})
		if len(ready) != 2 || ready[0] != test.want || ready[1] != (tea.PasteMsg{Content: "ok"}) {
			t.Fatalf("a %d byte paste gave %d messages, want the first to be %T and the next paste whole", test.size, len(ready), test.want)
		}
	}
}
