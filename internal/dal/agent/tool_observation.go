package agent

import (
	"bytes"
	"encoding/json/jsontext"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
	model "github.com/gosuda/dalgona/llm"
)

func isExecPoll(name string, args jsontext.Value) bool {
	if name != "exec" {
		return false
	}
	fields, err := readArgFields(args)
	return err == nil && fields.action == "poll"
}

type stagnationScan struct {
	name      string
	wantSig   string
	streak    int
	completed map[string]event.ToolCompleted
}

func toolStagnated(path []event.Seqd, name string) bool {
	scan := stagnationScan{name: name, completed: make(map[string]event.ToolCompleted)}
	for _, p := range slices.Backward(path) {
		stop, tripped := scan.observe(p.Event)
		if tripped {
			return true
		}
		if stop {
			return false
		}
	}
	return false
}

func (s *stagnationScan) observe(item event.Event) (bool, bool) {
	switch value := item.(type) {
	case event.UserMessage:
		return true, false
	case event.ToolCompleted:
		s.completed[value.CallID] = value
		return false, false
	case event.ToolStarted:
		return s.observeStarted(value)
	default:
		return false, false
	}
}

func (s *stagnationScan) observeStarted(start event.ToolStarted) (bool, bool) {
	done, ok := s.completed[start.CallID]
	if !ok {
		return false, false
	}
	if done.OK {
		return start.Tool == s.name || start.Class == classString(tool.ClassEdit) || start.Class == classString(tool.ClassExec), false
	}
	if start.Tool != s.name {
		return false, false
	}
	sig := normalizeErrorSignature(done.Output)
	if sig == "" || (s.wantSig != "" && sig != s.wantSig) {
		return true, false
	}
	s.wantSig = sig
	s.streak++
	return false, s.streak >= stagnationLimit
}

func callKey(name string, args jsontext.Value) string {
	canonical := jsontext.Value(bytes.Clone(args))
	if err := canonical.Canonicalize(); err != nil {
		return name + "\x00" + string(args)
	}
	return name + "\x00" + string(canonical)
}

type argFields struct {
	command       string
	cwd           string
	justification string
	path          string
	action        string
	escalate      bool
}

func readArgFields(args jsontext.Value) (argFields, error) {
	var out argFields
	decoder := jsontext.NewDecoder(bytes.NewReader(args))
	err := model.ReadObjectFields(decoder, func(name string) error {
		var err error
		switch name {
		case "command":
			out.command, err = model.ReadString(decoder)
		case "cwd":
			out.cwd, err = model.ReadString(decoder)
		case "justification":
			out.justification, err = model.ReadString(decoder)
		case "path":
			out.path, err = model.ReadString(decoder)
		case "action":
			out.action, err = model.ReadString(decoder)
		case "escalate":
			out.escalate, err = model.ReadBool(decoder)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
	return out, err
}
