package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type diffKind uint8

const (
	diffMeta diffKind = iota
	diffHunk
	diffContext
	diffAdded
	diffRemoved
	diffNote
)

type diffRow struct {
	kind diffKind
	old  int
	new  int
	text string
}

type hunkCursor struct {
	old, fresh, oldLeft, freshLeft int
	numbered, open                 bool
}

func parseDiff(diff string) []diffRow {
	lines := textLines(diff)
	rows := make([]diffRow, 0, len(lines))
	var c hunkCursor
	for _, line := range lines {
		afterBody := len(rows) > 0 && rows[len(rows)-1].kind >= diffContext
		rows = append(rows, c.row(line, afterBody))
	}
	return rows
}

func (c *hunkCursor) row(line string, afterBody bool) diffRow {
	switch {
	case strings.HasPrefix(line, "@@"):
		*c = hunkHeader(line)
		return diffRow{kind: diffHunk, text: line}
	case afterBody && strings.HasPrefix(line, "\\"):
		return diffRow{kind: diffNote, text: line}
	case !c.open:
		return diffRow{kind: diffMeta, text: line}
	}
	return c.body(line)
}

func (c *hunkCursor) body(line string) diffRow {
	r := diffRow{kind: diffContext, text: line}
	switch {
	case strings.HasPrefix(line, "+"):
		r.kind = diffAdded
		r.new = take(&c.fresh, &c.freshLeft)
	case strings.HasPrefix(line, "-"):
		r.kind = diffRemoved
		r.old = take(&c.old, &c.oldLeft)
	case c.oldLeft > 0 && c.freshLeft > 0:
		r.old = take(&c.old, &c.oldLeft)
		r.new = take(&c.fresh, &c.freshLeft)
	}
	c.open = !c.numbered || c.oldLeft+c.freshLeft > 0
	return r
}

func take(next, left *int) int {
	if *left == 0 {
		return 0
	}
	n := *next
	*next++
	*left--
	return n
}

func hunkHeader(line string) hunkCursor {
	unnumbered := hunkCursor{open: true}
	rest, ok := strings.CutPrefix(line, "@@ -")
	if !ok {
		return unnumbered
	}
	ranges, _, ok := strings.Cut(rest, " @@")
	if !ok {
		return unnumbered
	}
	oldRange, newRange, ok := strings.Cut(ranges, " +")
	if !ok {
		return unnumbered
	}
	old, oldLeft, okOld := hunkRange(oldRange)
	fresh, freshLeft, okNew := hunkRange(newRange)
	if !okOld || !okNew {
		return unnumbered
	}
	return hunkCursor{old: old, fresh: fresh, oldLeft: oldLeft, freshLeft: freshLeft, numbered: true, open: oldLeft+freshLeft > 0}
}

func hunkRange(text string) (start, count int, ok bool) {
	first, length, explicit := strings.Cut(text, ",")
	start, ok = decimal(first)
	if !ok {
		return 0, 0, false
	}
	count = 1
	if explicit {
		if count, ok = decimal(length); !ok {
			return 0, 0, false
		}
	}
	if (count > 0 && start < 1) || count > math.MaxInt-start {
		return 0, 0, false
	}
	return start, count, true
}

func decimal(text string) (int, bool) {
	if text == "" || text[0] < '0' || text[0] > '9' {
		return 0, false
	}
	n, err := strconv.Atoi(text)
	return n, err == nil
}

func numberWidth(rows []diffRow) int {
	top := 0
	for _, r := range rows {
		top = max(top, r.old, r.new)
	}
	if top == 0 {
		return 0
	}
	return len(strconv.Itoa(top))
}

func lineNumber(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func (m *model) diffRowText(r diffRow, width int) string {
	t := m.screen.theme
	if r.kind == diffMeta {
		return t.paint(roleDim, r.text)
	}
	if r.kind == diffHunk {
		if !t.known {
			return t.paint(roleDim, r.text)
		}
		return t.paintBold(roleDim, r.text)
	}
	gutter := ""
	if width > 0 {
		gutter = t.paintSubtle(fmt.Sprintf("%*s %*s ", width, lineNumber(r.old), width, lineNumber(r.new)))
	}
	return gutter + diffBodyPaint(t, r)
}

func diffBodyPaint(t theme, r diffRow) string {
	switch r.kind {
	case diffAdded:
		return t.paintChange(roleAddedText, r.text)
	case diffRemoved:
		return t.paintChange(roleFailedText, r.text)
	case diffNote:
		return t.paintSubtle(r.text)
	case diffContext:
		return t.paint(roleDim, r.text)
	case diffMeta, diffHunk:
		return r.text
	}
	return r.text
}
