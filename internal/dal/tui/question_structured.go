package tui

import (
	"encoding/json/jsontext"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type askPages struct {
	details  []askDetail
	review   int
	revising bool
	panel    string
	edit     string
	caret    int
	problem  string
	scroll   int
	inputSeq int
}

type askDetail struct {
	note        string
	optionNotes []string
	skipped     bool
	edited      bool
}

func (c *questionCard) startAsk(received time.Time) {
	c.deadline = received.Add(time.Duration(max(0, c.params.ExpiresAt-c.params.ServerTime)) * time.Millisecond)
	c.ask = &askPages{details: make([]askDetail, len(c.params.Questions))}
	c.typing = false
	for i, q := range c.params.Questions {
		c.typed[i] = q.Default.Text
		c.ask.details[i].optionNotes = make([]string, len(q.Options))
		for j, o := range q.Options {
			c.picked[i][j] = slices.Contains(q.Default.Picks, o.ID)
		}
	}
	c.showAskPage(0)
}

func (c *questionCard) askWaiting(now time.Time) bool {
	return c.ask != nil && !now.Before(c.deadline)
}

func (m *model) activeAsk() *questionCard {
	if len(m.approvals) == 0 {
		return nil
	}
	card := m.approvals[0].card
	if card == nil || card.ask == nil {
		return nil
	}
	return card
}

func (m *model) currentTurnAsk() *questionCard {
	card := m.activeAsk()
	if card == nil || card.threadID != m.thread.id || m.otherTurn(card.params.TurnID) {
		return nil
	}
	return card
}

func (c *questionCard) canRestoreSteer(msg resultMsg, now time.Time) bool {
	return !c.sent && !c.askWaiting(now) && msg.seq == c.ask.inputSeq && msg.value == (requestKey{c.threadID, c.requestID})
}

func (m *model) editingAsk() bool {
	card := m.activeAsk()
	return card != nil && card.ask.edit != "" && !m.approvals[0].steer
}

func (m *model) pasteAsk(card *questionCard, text string) bool {
	if m.review != nil {
		return true
	}
	if m.approvals[0].steer {
		return m.refuseComposerText(text)
	}
	if card.ask.edit != "" {
		if card.editAskText("", text) {
			card.ask.inputSeq++
		}
	} else {
		m.rearmOpenDecision()
	}
	return true
}

func (m *model) structuredQuestionKey(card *questionCard, msg tea.KeyPressMsg, armed bool) tea.Cmd {
	if m.approvals[0].steer {
		if card.askWaiting(m.now()) {
			return nil
		}
		return m.steerApprovalKey(msg, &m.approvals[0])
	}
	if m.screen.height < decisionMinWindow || panelRowWidth(&m.screen) < len("Enter Submit") {
		return nil
	}
	if m.scrollAsk(card, msg.String()) {
		return nil
	}
	if !armed && !card.canFocusAsk(msg.String()) {
		return nil
	}
	if action := card.askKey(msg); action != cardStay {
		m.sendAsk(card, action)
	}
	return nil
}

func (c *questionCard) canFocusAsk(key string) bool {
	switch key {
	case "up", "down", "tab", "shift+tab":
		return c.ask.edit == ""
	case "enter", "esc", "alt+enter", "ctrl+enter":
		return false
	default:
		return c.ask.edit != ""
	}
}

func askResolution(resolution string) string {
	if resolution == "cancelled" {
		return "Question dismissed"
	}
	return questionResolvedNotice(resolution, true)
}

func (c *questionCard) showAskPage(index int) {
	a := c.ask
	c.index = index
	a.edit, a.panel, a.problem, a.scroll = "", "", "", -1
	if c.isReview() {
		a.review, a.revising = index, false
	} else if c.freeText() && !a.details[index].skipped {
		c.editAsk("text")
	}
}

func (c *questionCard) askField() *string {
	i := c.index
	switch c.ask.edit {
	case "note":
		return &c.ask.details[i].note
	case "optionNotes":
		return &c.ask.details[i].optionNotes[c.cursor[i]]
	default:
		return &c.typed[i]
	}
}

func (c *questionCard) editAsk(field string) {
	c.ask.edit = field
	c.ask.caret = len(*c.askField())
	c.ask.scroll = -1
}

func (c *questionCard) askMultiline() bool {
	return c.ask.edit == "text" && c.params.Questions[c.index].Input == "textarea"
}

func (c *questionCard) editAskText(key, text string) bool {
	a := c.ask
	value := c.askField()
	draft := textinput.Draft{Text: *value, Selection: textinput.Range{Start: a.caret, End: a.caret}}
	next, err := editAskDraft(draft, key, text)
	if err != nil {
		a.problem = "Edit refused: " + err.Error()
		return true
	}
	a.caret = next.Selection.Start
	if *value == next.Text {
		return draft.Selection != next.Selection
	}
	*value = next.Text
	a.problem, a.scroll = "", -1
	detail := &a.details[c.index]
	detail.edited = true
	if a.edit == "text" || a.edit == "other" {
		detail.skipped = false
		if !c.multi() {
			clear(c.picked[c.index])
		}
	}
	return true
}

func editAskDraft(draft textinput.Draft, key, text string) (textinput.Draft, error) {
	switch key {
	case "backspace":
		return draft.DeleteBackward()
	case "delete":
		return draft.DeleteForward()
	case "ctrl+u":
		return textinput.Draft{}, nil
	case "home", "end", "left", "right":
		at, err := askCaret(draft, key)
		draft.Selection = textinput.Range{Start: at, End: at}
		return draft, err
	}
	if text == "" {
		return draft, nil
	}
	return draft.Replace(textinput.Answer, text)
}

func askCaret(draft textinput.Draft, key string) (int, error) {
	at := draft.Selection.Start
	switch key {
	case "home":
		return 0, nil
	case "end":
		return len(draft.Text), nil
	case "left":
		return textinput.PreviousClusterBoundary(draft.Text, at)
	default:
		return textinput.NextClusterBoundary(draft.Text, at)
	}
}

func (c *questionCard) askEditorKey(msg tea.KeyPressMsg) bool {
	key := msg.String()
	if msg.Code == tea.KeyExtended {
		return c.editAskText("", msg.Text)
	}
	switch key {
	case "esc", "tab", "shift+tab", "ctrl+enter", "alt+enter":
		c.ask.edit = ""
	case "enter":
		switch {
		case c.askMultiline():
			return c.editAskText("", "\n")
		case c.ask.edit == "text":
			c.nextAskPage()
		default:
			c.ask.edit = ""
		}
	default:
		return c.editAskText(key, msg.Text)
	}
	return true
}

func (c *questionCard) askKey(msg tea.KeyPressMsg) cardAction {
	key := msg.String()
	action, handled := cardStay, true
	switch {
	case c.ask.edit != "":
		handled = c.askEditorKey(msg)
	case c.ask.panel != "":
		action, handled = c.askPanelKey(key)
	case key == "d":
		c.ask.panel = "dismiss"
	case key == "?":
		c.ask.panel, c.ask.scroll = "actions", 0
	case c.isReview():
		action, handled = c.askReviewKey(key)
	case key == "esc", key == "left":
		action, handled = c.askBack(key)
	default:
		handled = c.askChoiceKey(key)
	}
	if handled {
		c.ask.inputSeq++
	}
	return action
}

func (c *questionCard) askBack(key string) (cardAction, bool) {
	switch {
	case c.ask.revising:
		c.showAskPage(len(c.params.Questions))
	case c.index > 0:
		c.showAskPage(c.index - 1)
	case key == "esc":
		if !slices.ContainsFunc(c.ask.details, func(d askDetail) bool { return d.edited }) {
			return cardDismiss, true
		}
		c.ask.panel = "dismiss"
	default:
		return cardStay, false
	}
	return cardStay, true
}

func (c *questionCard) askPanelKey(key string) (cardAction, bool) {
	if c.ask.panel == "dismiss" && key == "enter" {
		return cardDismiss, true
	}
	if key == "esc" || key == c.askPanelShortcut() {
		c.ask.panel, c.ask.scroll = "", -1
		return cardStay, true
	}
	return cardStay, false
}

func (c *questionCard) askPanelShortcut() string {
	switch c.ask.panel {
	case "preview":
		return "p"
	case "actions":
		return "?"
	default:
		return "d"
	}
}

func (c *questionCard) askReviewKey(key string) (cardAction, bool) {
	a := c.ask
	n := len(c.params.Questions)
	switch key {
	case "up", "shift+tab":
		a.review = (a.review + n) % (n + 1)
	case "down", "tab":
		a.review = (a.review + 1) % (n + 1)
	case "esc", "left":
		c.showAskPage(n - 1)
	case "e", "enter":
		if a.review == n && key == "enter" {
			a.scroll = -1
			return c.submitAsk(), true
		}
		a.revising = true
		if a.review == n {
			a.review = 0
		}
		c.showAskPage(a.review)
	default:
		return cardStay, false
	}
	a.scroll = -1
	return cardStay, true
}

func (c *questionCard) askDigit(key string) bool {
	n, ok := digitRow(key)
	if !ok || n >= c.rows(c.index) {
		return false
	}
	c.chooseAsk(n)
	return true
}

func (c *questionCard) askChoiceKey(key string) bool {
	a := c.ask
	switch key {
	case "up", "shift+tab":
		return c.moveAskFocus(-1)
	case "down", "tab":
		return c.moveAskFocus(1)
	case "enter", "right":
		c.nextAskPage()
	case "s":
		a.details[c.index].skipped, a.details[c.index].edited = true, true
		c.nextAskPage()
	case "space":
		c.chooseAsk(c.cursor[c.index])
	case "p":
		a.panel, a.scroll = "preview", 0
		return true
	default:
		if !c.askShortcut(key) {
			return false
		}
	}
	a.scroll = -1
	return true
}

func (c *questionCard) moveAskFocus(delta int) bool {
	n := c.rows(c.index)
	if n < 2 {
		return false
	}
	c.cursor[c.index] = (c.cursor[c.index] + delta + n) % n
	c.ask.scroll = -1
	return true
}

func (c *questionCard) verdict(key string) bool {
	if c.params.Questions[c.index].Input != "boolean" || (key != "y" && key != "n") {
		return false
	}
	row := 0
	if key == "n" {
		row = 1
	}
	c.chooseAsk(row)
	c.nextAskPage()
	return true
}

func (c *questionCard) askShortcut(key string) bool {
	if c.verdict(key) {
		return true
	}
	i := c.index
	q := c.params.Questions[i]
	row := c.cursor[i]
	switch key {
	case "n", "a":
		c.editAsk("note")
	case "o":
		c.askOptionNote(row)
	case "e":
		switch {
		case c.freeText():
			c.editAsk("text")
		case q.IsOther:
			c.chooseAsk(len(q.Options))
		default:
			return false
		}
	default:
		return c.askDigit(key)
	}
	return true
}

func (c *questionCard) askOptionNote(row int) {
	i := c.index
	if row >= len(c.picked[i]) || !c.picked[i][row] || c.ask.details[i].skipped {
		c.ask.problem = "Choose this option before adding a note."
		return
	}
	c.editAsk("optionNotes")
}

func (c *questionCard) chooseAsk(row int) {
	i := c.index
	c.cursor[i], c.ask.scroll, c.ask.problem = row, -1, ""
	if c.freeText() {
		c.editAsk("text")
		return
	}
	if row == len(c.picked[i]) {
		c.editAsk("other")
		return
	}
	d := &c.ask.details[i]
	selected := !c.multi() || !c.picked[i][row] || d.skipped
	if !c.multi() {
		clear(c.picked[i])
		c.typed[i] = ""
	}
	c.picked[i][row] = selected
	d.skipped, d.edited = false, true
}

func (c *questionCard) askProblem(i int) string {
	if c.ask.details[i].skipped || slices.Contains(c.picked[i], true) {
		return ""
	}
	value := c.typed[i]
	if value == "" {
		return "Answer or Skip this question."
	}
	q := c.params.Questions[i]
	switch q.Input {
	case "date":
		if _, err := time.Parse(time.DateOnly, value); err != nil {
			return "Enter a date as YYYY-MM-DD."
		}
	case "number", "range":
		return askNumberProblem(q, value)
	}
	return ""
}

func askNumberProblem(q rpc.ToolRequestUserInputQuestion, value string) string {
	raw := jsontext.Value(value)
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || raw.Kind() != jsontext.KindNumber || !raw.IsValid() {
		return "Enter a finite JSON number."
	}
	if q.Min != nil && n < *q.Min || q.Max != nil && n > *q.Max {
		return "Enter a number within the bounds."
	}
	return ""
}

func (c *questionCard) nextAskPage() {
	if problem := c.askProblem(c.index); problem != "" {
		c.ask.problem = problem
		return
	}
	if c.ask.revising {
		c.showAskPage(len(c.params.Questions))
		return
	}
	c.showAskPage(c.index + 1)
}

func (c *questionCard) submitAsk() cardAction {
	for i := range c.params.Questions {
		if problem := c.askProblem(i); problem != "" {
			c.showAskPage(i)
			c.ask.revising, c.ask.problem = true, problem
			return cardStay
		}
	}
	return cardSubmit
}

func (c *questionCard) askAnswer(i int) rpc.StructuredAnswer {
	d := &c.ask.details[i]
	answer := rpc.StructuredAnswer{Note: d.note}
	if d.skipped {
		return answer
	}
	q := c.params.Questions[i]
	if len(q.Options) == 0 {
		answer.Text = c.typed[i]
		return answer
	}
	answer.Other = c.typed[i]
	for j, picked := range c.picked[i] {
		if !picked {
			continue
		}
		id := q.Options[j].ID
		answer.Picks = append(answer.Picks, id)
		if note := d.optionNotes[j]; note != "" {
			if answer.OptionNotes == nil {
				answer.OptionNotes = make(map[string]string)
			}
			answer.OptionNotes[id] = note
		}
	}
	return answer
}

func (m *model) sendAsk(card *questionCard, action cardAction) {
	answers := make(rpc.StructuredAnswers, len(card.params.Questions))
	if action == cardSubmit {
		for i, q := range card.params.Questions {
			answers[q.ID] = card.askAnswer(i)
		}
	}
	payload, err := rpc.Marshal(answers)
	if err != nil {
		card.ask.problem = "Answer not sent: " + failureCause(err)
		return
	}
	if card.askWaiting(m.now()) {
		return
	}
	select {
	case card.answer <- requestAnswer{value: payload}:
		card.sent = true
		card.ask.panel, card.ask.problem = "", ""
	default:
		card.ask.problem = "Answer not sent. Wait for the previous response."
	}
}

func (m *model) correctStructuredAsk(c *questionCard, event rpc.WarningNotification) {
	if event.Reason == "" || event.Message == "" {
		return
	}
	path, ok := strings.CutPrefix(event.Field, "answers.")
	if event.Field == "answers" {
		c.showAskPage(len(c.params.Questions))
	} else if !ok || !c.correctAskField(path) {
		return
	}
	c.sent = false
	c.ask.problem = textinput.DisplayLine(event.Message)
	if m.approvals[0].card == c {
		m.resetArm(&m.approvals[0])
	}
}

func askCorrectionTarget(q rpc.ToolRequestUserInputQuestion, name, option string) bool {
	if name == "optionNotes" {
		return len(q.Options) > 0
	}
	if option != "" {
		return false
	}
	switch name {
	case "", "note":
		return true
	case "text":
		return len(q.Options) == 0
	case "other":
		return q.IsOther
	case "picks":
		return len(q.Options) > 0
	default:
		return false
	}
}

func (c *questionCard) correctAskField(path string) bool {
	id, field, _ := strings.Cut(path, ".")
	i := slices.IndexFunc(c.params.Questions, func(q rpc.ToolRequestUserInputQuestion) bool { return q.ID == id })
	if i < 0 {
		return false
	}
	name, option, _ := strings.Cut(field, ".")
	if !askCorrectionTarget(c.params.Questions[i], name, option) {
		return false
	}
	if option != "" {
		row := slices.IndexFunc(c.params.Questions[i].Options, func(o rpc.ToolRequestUserInputOption) bool { return o.ID == option })
		if row < 0 {
			return false
		}
		c.cursor[i] = row
	}
	c.showAskPage(i)
	c.ask.revising = true
	switch name {
	case "text", "note":
		c.editAsk(name)
	case "other":
		c.cursor[i] = len(c.picked[i])
		c.editAsk(name)
	case "optionNotes":
		if option != "" {
			c.askOptionNote(c.cursor[i])
		}
	}
	return true
}
