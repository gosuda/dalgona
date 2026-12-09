package tui

import "strings"

func guardInlineOutput(text string) string {
	if !strings.ContainsRune(text, '\x1b') {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] != '\x1b' {
			out.WriteByte(text[i])
			i++
			continue
		}
		if skip, ok := forbiddenInlineEscape(text[i:]); ok {
			i += skip
			continue
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

func forbiddenInlineEscape(s string) (int, bool) {
	if len(s) < 2 || s[0] != '\x1b' {
		return 0, false
	}
	if s[1] == 'c' {
		return 2, true
	}
	params, final, seqLen := parseCSISequence(s)
	if seqLen == 0 || !isForbiddenInlineCSI(params, final) {
		return 0, false
	}
	return seqLen, true
}

func parseCSISequence(s string) (string, byte, int) {
	if len(s) < 3 || s[1] != '[' {
		return "", 0, 0
	}
	j := 2
	for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
		j++
	}
	if j >= len(s) || s[j] < 0x40 || s[j] > 0x7e {
		return "", 0, 0
	}
	return s[2:j], s[j], j + 1
}

func isForbiddenInlineCSI(params string, final byte) bool {
	switch final {
	case 'J':
		return true
	case 'H', 'f':
		return isHomeCSI(params)
	case 'h', 'l':
		return isAltScreenCSI(params)
	}
	return false
}

func isHomeCSI(params string) bool {
	row, col, _ := strings.Cut(params, ";")
	return isHomeCoord(row) && isHomeCoord(col)
}

func isHomeCoord(param string) bool {
	trimmed := strings.TrimLeft(param, "0")
	return trimmed == "" || trimmed == "1"
}

func isAltScreenCSI(params string) bool {
	switch params {
	case "?1049", "?1047", "?47":
		return true
	}
	return false
}

func guardInlineLine(line string) string {
	cleaned := guardInlineOutput(line)
	if !strings.ContainsAny(cleaned, "\r\n") {
		return cleaned
	}
	return strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(cleaned)
}

func guardCommitLines(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = guardInlineLine(line)
	}
	return out
}

func (m *model) hasPrintedKey(key string) bool {
	if key == "" {
		return false
	}
	_, ok := m.out.printed[key]
	return ok
}

func (m *model) guardCommit(key string, lines []string) {
	if m.hasPrintedKey(key) {
		return
	}
	m.commit(key, guardCommitLines(lines))
}
