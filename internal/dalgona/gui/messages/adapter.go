package messages

import (
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

type Activity struct {
	State    uilanguage.State
	Reported string
	Reason   string
}

func (a Activity) Label() (mark, spoken string) {
	if a.State == uilanguage.Unknown {
		if !textinput.Eligible(a.Reported) {
			return "", "Unknown"
		}
		return "", a.Reported
	}
	label := a.State.Label()
	if a.State == uilanguage.Waiting && textinput.Eligible(a.Reason) {
		return label.Mark, label.Word + " · " + a.Reason
	}
	return label.Mark, label.Word
}

func counted(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return strings.Replace(many, "{count}", strconv.Itoa(count), 1)
}
