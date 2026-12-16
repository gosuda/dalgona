//go:build gui

package compose

import (
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
)

func Cases() []cases.Case {
	chat := guitest.Scene{Setup: conversation}
	files := guitest.Scene{Setup: workspace}
	incompatible := guitest.Scene{Setup: textOnly}
	gallery := []cases.Case{
		{Component: 9, Route: "composer", State: "empty", Step: "first-paint", Scene: chat, Exercise: firstPaint("")},
		{Component: 9, Route: "composer", State: "draft", Step: "first-paint", Scene: guitest.Scene{Setup: conversation, Draft: typed}, Exercise: firstPaint(typed)},
		{Component: 9, Route: "composer", State: "draft", Step: "typed", Scene: chat, Exercise: typeDraft},
		{Component: 9, Route: "composer", State: "draft", Step: "selected", Scene: chat, Exercise: selectDraft},
		{Component: 9, Route: "composer", State: "correction", Step: "rejected-edit", Scene: chat, Exercise: rejectedEdit},
		{Component: 9, Route: "composer", State: "preedit", Step: "enter", Scene: chat, Exercise: preedit},
		{Component: 9, Route: "composer", State: "history", Step: "recall", Scene: chat, Exercise: recall},
		{Component: 9, Route: "composer", State: "history", Step: "search", Scene: chat, Exercise: historySearch},
		{Component: 9, Route: "composer", State: "completion", Step: "opened", Scene: chat, Exercise: slash},
		{Component: 9, Route: "composer", State: "completion", Step: "focused", Scene: chat, Exercise: slashFocus},
		{Component: 9, Route: "composer", State: "completion", Step: "cancelled", Scene: chat, Exercise: slashCancel},
		{Component: 9, Route: "composer", State: "busy", Step: "send", Scene: guitest.Scene{Setup: sendTurn}, Exercise: send},
		{Component: 9, Route: "composer", State: "busy", Step: "steer", Scene: chat, Exercise: steer},
		{Component: 9, Route: "composer", State: "interrupt", Step: "armed", Scene: chat, Exercise: arm},
		{Component: 9, Route: "composer", State: "interrupt", Step: "confirmed", Scene: guitest.Scene{Setup: stopTurn}, Exercise: interrupt},
		{Component: 11, Route: "completion", State: "files", Step: "pending", Scene: files, Exercise: pending},
		{Component: 11, Route: "completion", State: "files", Step: "opened", Scene: files, Exercise: openFiles},
		{Component: 11, Route: "completion", State: "files", Step: "focused", Scene: files, Exercise: selectFile},
		{Component: 11, Route: "completion", State: "files", Step: "accepted", Scene: files, Exercise: acceptFile},
		{Component: 11, Route: "completion", State: "files", Step: "cancelled", Scene: files, Exercise: cancelFiles},
		{Component: 11, Route: "completion", State: "permission", Step: "declined", Scene: guitest.Scene{Setup: denied}, Exercise: deniedFiles},
		{Component: 12, Route: "attachments", State: "text", Step: "pasted", Scene: chat, Exercise: paste},
		{Component: 12, Route: "attachments", State: "text", Step: "expanded", Scene: chat, Exercise: expand},
		{Component: 12, Route: "attachments", State: "text", Step: "removed", Scene: chat, Exercise: removeText},
		{Component: 12, Route: "attachments", State: "image", Step: "dropped", Scene: chat, Exercise: dropImage},
		{Component: 12, Route: "attachments", State: "image", Step: "removed", Scene: chat, Exercise: removeImage},
		{Component: 12, Route: "attachments", State: "image", Step: "refused", Scene: incompatible, Exercise: refuseImage},
		{Component: 12, Route: "attachments", State: "image", Step: "correction", Scene: incompatible, Exercise: correctImage},
		{Component: 13, Route: "queue", State: "queued", Step: "alt-enter", Scene: chat, Exercise: queued},
		{Component: 13, Route: "queue", State: "held", Step: "reconnecting", Scene: chat, Exercise: held},
		{Component: 13, Route: "queue", State: "correction", Step: "recall-latest", Scene: chat, Exercise: editLatest},
		{Component: 13, Route: "queue", State: "correction", Step: "remove-first", Scene: chat, Exercise: removeFirst},
	}
	for i := range gallery {
		if gallery[i].Step != "first-paint" {
			gallery[i].Exercise = inputBeforeTextResize(gallery[i].Exercise)
		}
	}
	return gallery
}
