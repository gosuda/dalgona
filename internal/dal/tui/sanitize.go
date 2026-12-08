package tui

import (
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

func displayText(text string) string {
	for i := 0; i < len(text); i++ {
		if b := text[i]; b == '\n' || b == '\t' || b >= ' ' && b < 0x7f {
			continue
		}
		return string(appendDisplay(nil, text))
	}
	return text
}

func appendDisplay(dst []byte, src string) []byte {
	for i := 0; i < len(src); {
		r, size := utf8.DecodeRuneInString(src[i:])
		if r == utf8.RuneError && size <= 1 {
			dst = append(dst, src[i])
			i++
			continue
		}
		if esc, ok := controlEscape(r); ok {
			dst = append(dst, esc...)
		} else {
			dst = append(dst, src[i:i+size]...)
		}
		i += size
	}
	return dst
}

func controlEscape(r rune) (string, bool) {
	switch {
	case r == '\n' || r == '\t':
		return "", false
	case r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f || textinput.IsLineBreak(r) || isBidiControl(r):
		return "<U+" + hex4(r) + ">", true
	}
	return "", false
}

func isBidiControl(r rune) bool {
	switch {
	case r == 0x061c:
		return true
	case r >= 0x200e && r <= 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

func controlDisplay(cluster string) string {
	if r, size := utf8.DecodeRuneInString(cluster); size == len(cluster) {
		if esc, ok := controlEscape(r); ok {
			return esc
		}
	}
	return cluster
}

func hex4(r rune) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[r>>12&0xf], digits[r>>8&0xf], digits[r>>4&0xf], digits[r&0xf]})
}

func sanitizeText(text string) string {
	return string(appendSanitized(nil, []byte(text)))
}

func appendSanitized(dst, src []byte) []byte {
	start := 0
	for i := 0; i < len(src); {
		if size := verbatimLen(src[i:]); size > 0 {
			i += size
			continue
		}
		dst = append(dst, src[start:i]...)
		dst, i = appendReplaced(dst, src, i)
		start = i
	}
	return append(dst, src[start:]...)
}

func verbatimLen(src []byte) int {
	c := src[0]
	switch {
	case c >= ' ' && c < 0x7f || c == '\n' || c == '\t':
		return 1
	case c < utf8.RuneSelf:
		return 0
	}
	r, size := utf8.DecodeRune(src)
	if r == utf8.RuneError && size == 1 {
		return 0
	}
	if _, ok := controlEscape(r); ok {
		return 0
	}
	return size
}

func appendReplaced(dst, src []byte, i int) ([]byte, int) {
	switch {
	case src[i] == 0x1b:
		return dst, skipEscapeSequence(src, i)
	case src[i] == '\r' && i+1 < len(src) && src[i+1] == '\n':
		return dst, i + 1
	}
	r, size := utf8.DecodeRune(src[i:])
	if r == utf8.RuneError && size == 1 {
		return utf8.AppendRune(dst, utf8.RuneError), i + 1
	}
	esc, _ := controlEscape(r)
	return append(dst, esc...), i + size
}

func skipEscapeSequence(text []byte, i int) int {
	i++
	if i >= len(text) {
		return i
	}
	switch text[i] {
	case '[':
		return skipCSI(text, i)
	case ']', 'P', 'X', '^', '_':
		return skipStringSequence(text, i)
	default:
		return skipShortEscape(text, i)
	}
}

func skipCSI(text []byte, i int) int {
	for i++; i < len(text) && (text[i] < 0x40 || text[i] > 0x7e); i++ {
	}
	if i < len(text) {
		i++
	}
	return i
}

func skipStringSequence(text []byte, i int) int {
	for i++; i < len(text); i++ {
		switch {
		case text[i] == 0x07:
			return i + 1
		case text[i] == 0x1b && i+1 < len(text) && text[i+1] == '\\':
			return i + 2
		}
	}
	return i
}

func skipShortEscape(text []byte, i int) int {
	for ; i < len(text) && text[i] >= 0x20 && text[i] <= 0x2f; i++ {
	}
	return min(i+1, len(text))
}

func sanitizeItem(item rpc.Item) rpc.Item {
	item.Command = sanitizeText(item.Command)
	item.Cwd = sanitizeText(item.Cwd)
	item.Text = sanitizeText(item.Text)
	item.Output = sanitizeText(item.Output)
	item.Tool = sanitizeText(item.Tool)
	item.Server = sanitizeText(item.Server)
	item.Type = sanitizeText(item.Type)
	item.Status = sanitizeText(item.Status)
	if item.Changes != nil {
		changes := make([]rpc.FileChange, len(item.Changes))
		for i, change := range item.Changes {
			change.Path = sanitizeText(change.Path)
			change.Diff = sanitizeText(change.Diff)
			changes[i] = change
		}
		item.Changes = changes
	}
	return item
}
