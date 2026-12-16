package tui

import (
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	asciiRail = "--"
	nerdRail  = "⎯⎯"
	asciiMark = "*"
	nerdMark  = "⬤"
)

func newEffortPick(item rpc.Model, active string) effortPick {
	options := item.SupportedReasoningEfforts
	pick := effortPick{levels: make([]string, 0, len(options)), base: options[0].ReasoningEffort}
	for _, option := range options {
		level := option.ReasoningEffort
		if level == "auto" {
			pick.auto = true
		} else {
			pick.levels = append(pick.levels, level)
			if pick.fixed == "" || level == item.DefaultReasoningEffort {
				pick.fixed = level
			}
		}
		if level == item.DefaultReasoningEffort {
			pick.base = level
		}
	}
	if slices.Contains(pick.levels, active) || (pick.auto && active == "auto") {
		pick.base = active
	}
	pick.current = pick.base
	return pick
}

func (p effortPick) hint() string {
	hint := listHint
	if len(p.levels) > 1 {
		hint = modelHint
	}
	if p.auto && len(p.levels) > 0 {
		return autoHint + hint
	}
	return hint
}

func (p *effortPick) adjust(key string) {
	if len(p.levels) == 0 {
		return
	}
	if p.current == "auto" {
		p.current = p.fixed
		return
	}
	i := slices.Index(p.levels, p.current)
	switch key {
	case "ctrl+t":
		if p.auto {
			p.fixed, p.current = p.current, "auto"
		}
	case "left":
		p.current = p.levels[max(0, i-1)]
	case "right":
		p.current = p.levels[min(len(p.levels)-1, i+1)]
	}
}

func (m *model) effortControl(p effortPick, selected bool) string {
	if !selected {
		return m.screen.dockTheme().paint(roleDim, p.current)
	}
	rail, mark := asciiRail, asciiMark
	if m.iconSet().nerd {
		rail, mark = nerdRail, nerdMark
	}
	word := p.current
	if word == "auto" {
		word = mark + " auto"
	}
	if len(p.levels) < 2 {
		return word
	}
	width := panelBodyWidth(&m.screen)
	stops := len(p.levels) * (m.screen.cells(rail) + 1)
	if p.current != "auto" {
		stops += m.screen.cells(mark) - 1
	}
	if width < 42 || stops+m.screen.cells(word)+4 > width {
		return "< " + word + " >"
	}
	return m.effortBar(p, rail, mark, word)
}

func (m *model) effortBar(p effortPick, rail, mark, word string) string {
	var bar strings.Builder
	bar.Grow(len(p.levels)*(len(rail)+1) + len(mark) + len(word))
	for _, level := range p.levels {
		bar.WriteString(rail)
		if level == p.current {
			bar.WriteString(mark)
		} else {
			bar.WriteByte('o')
		}
	}
	if p.current == "auto" {
		return m.screen.dockTheme().paint(roleDim, bar.String()) + " " + word
	}
	bar.WriteByte(' ')
	bar.WriteString(word)
	return bar.String()
}
