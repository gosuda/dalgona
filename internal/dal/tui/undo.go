package tui

import "slices"

const maxUndo = 100

type editorState struct {
	text         []rune
	chips        []chip
	verbatimText []rune
	cursor, lead int
}

type undoLog struct {
	past, future []editorState
	typing       bool
	typedAt      int
}

func (c editor) state() editorState {
	return editorState{text: slices.Clone(c.text), chips: slices.Clone(c.chips), verbatimText: slices.Clone(c.verbatimText), cursor: c.cursor, lead: c.lead}
}

func (c *editor) restore(s editorState) {
	c.text, c.chips, c.verbatimText = s.text, s.chips, s.verbatimText
	c.cursor, c.lead, c.rowAffinity = s.cursor, s.lead, 0
}

func (c *editor) commit(before editorState, typed bool) {
	if slices.Equal(c.text, before.text) && slices.Equal(c.chips, before.chips) {
		return
	}
	log := &c.undo
	run := typed && log.typing && before.cursor == log.typedAt && before.lead == 0
	if !run {
		log.past = append(log.past, before)
		if len(log.past) > maxUndo {
			log.past = slices.Delete(log.past, 0, len(log.past)-maxUndo)
		}
	}
	log.future = nil
	log.typing, log.typedAt = typed, c.cursor
}

func (c *editor) stepUndo(from, to *[]editorState) {
	last := len(*from) - 1
	if last < 0 {
		return
	}
	*to = append(*to, c.state())
	c.restore((*from)[last])
	*from = (*from)[:last]
	c.undo.typing = false
}

func (c *editor) undoKey(key string) bool {
	switch key {
	case "ctrl+_", "ctrl+-", "ctrl+shift+-":
		c.stepUndo(&c.undo.past, &c.undo.future)
	case "ctrl+^", "ctrl+shift+6":
		c.stepUndo(&c.undo.future, &c.undo.past)
	default:
		return false
	}
	return true
}
