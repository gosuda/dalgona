package uilanguage

type Subject uint8

const (
	Thread Subject = 1 << iota
	Turn
	Item
	Request
	Connection
)

type State uint8

const (
	Unknown State = iota
	Working
	Waiting
	Done
	Failed
	Declined
	TimedOut
	Ready
	Stopped
	Offline
)

type Label struct {
	Key, Word, Mark, Ink string
	Subjects             Subject
}

var labels = [...]Label{
	Working:  {"inProgress", "Working", "▪", "text", Thread | Turn | Item},
	Waiting:  {"awaitingApproval", "Waiting", "?", "dim", Thread | Turn | Item | Request},
	Done:     {"completed", "Done", "+", "dim", Thread | Turn | Item},
	Failed:   {"failed", "Failed", "x", "failed-text", Thread | Turn | Item},
	Declined: {"declined", "Declined", "-", "dim", Item},
	TimedOut: {"timedOut", "Timed out", "~", "dim", Request | Item},
	Ready:    {"idle", "Ready", ":", "dim", Thread},
	Stopped:  {"interrupted", "Stopped", "/", "dim", Thread | Turn | Item},
	Offline:  {"disconnected", "Offline", "!", "warning-text", Connection | Thread},
}

func (s State) Label() Label {
	return labels[s]
}

var statuses = func() map[string]State {
	byKey := map[string]State{
		"active":           Working,
		"systemError":      Failed,
		"waitingOnRequest": Waiting,
		"notLoaded":        Ready,
	}
	for state, label := range States {
		byKey[label.Key] = state
	}
	return byKey
}()

func Status(key string) State {
	return statuses[key]
}

var topology = map[string]State{
	"idle":             Ready,
	"ready":            Ready,
	"running":          Working,
	"working":          Working,
	"active":           Working,
	"inprogress":       Working,
	"in_progress":      Working,
	"waiting":          Waiting,
	"awaiting":         Waiting,
	"awaitingapproval": Waiting,
	"awaitinginput":    Waiting,
	"blocked":          Waiting,
	"pending":          Waiting,
	"done":             Done,
	"completed":        Done,
	"succeeded":        Done,
	"failed":           Failed,
	"error":            Failed,
	"declined":         Declined,
	"cancelled":        Stopped,
	"canceled":         Stopped,
	"stopped":          Stopped,
	"interrupted":      Stopped,
	"offline":          Offline,
	"disconnected":     Offline,
	"timedout":         TimedOut,
	"timed_out":        TimedOut,
}

func Topology(normalized string) State {
	return topology[normalized]
}

func States(yield func(State, Label) bool) {
	for id := Working; int(id) < len(labels); id++ {
		if !yield(id, labels[id]) {
			return
		}
	}
}

const (
	NeedsApproval = "needs approval"
	NeedsAnswer   = "needs an answer"
)
