//go:build gui

package composer

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type mention struct {
	span  textinput.Range
	query string
}

type mentionSpec struct {
	fileQuery   string
	modelQuery  string
	modelsOnly  bool
	lineSuffix  string
	folderOnly  bool
	wantSymbols bool
}

func mentionAt(text string, caret int) (mention, bool) {
	if caret < 0 || caret > len(text) || !utf8.ValidString(text) {
		return mention{}, false
	}
	start := strings.LastIndexFunc(text[:caret], unicode.IsSpace)
	if start < 0 {
		start = 0
	} else {
		_, size := utf8.DecodeRuneInString(text[start:])
		start += size
	}
	end := strings.IndexFunc(text[caret:], unicode.IsSpace)
	if end < 0 {
		end = len(text)
	} else {
		end += caret
	}
	if start >= end || text[start] != '@' {
		return mention{}, false
	}
	return mention{span: textinput.Range{Start: start, End: end}, query: text[start+1 : end]}, true
}

func parseMentionQuery(query string) mentionSpec {
	if model, ok := strings.CutPrefix(query, "m:"); ok {
		return mentionSpec{modelQuery: model, modelsOnly: true}
	}
	base, suffix := splitLineRangeSuffix(query)
	folderOnly := strings.HasSuffix(base, "/")
	wantSymbols := base != "" && !folderOnly && suffix == ""
	return mentionSpec{
		fileQuery:   base,
		modelQuery:  query,
		lineSuffix:  suffix,
		folderOnly:  folderOnly,
		wantSymbols: wantSymbols,
	}
}

func splitLineRangeSuffix(query string) (base, suffix string) {
	colon := strings.LastIndexByte(query, ':')
	if colon <= 0 {
		return query, ""
	}
	cand := query[colon+1:]
	if !isLineRangeToken(cand) {
		return query, ""
	}
	return query[:colon], ":" + cand
}

func isLineRangeToken(s string) bool {
	if s == "" {
		return false
	}
	trimmed := strings.TrimPrefix(s, "L")
	a, b, hasDash := strings.Cut(trimmed, "-")
	if !isPositiveInt(a) {
		return false
	}
	if !hasDash {
		return true
	}
	return isPositiveInt(strings.TrimPrefix(b, "L"))
}

func isPositiveInt(s string) bool {
	if s == "" {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

func insertedPath(target string) string {
	return "@" + target + " "
}

const (
	modelRowLimit  = 4
	modelSubstring = 30000
)

func modelCandidate(id, name string) ranker.Candidate {
	label := id
	if strings.ContainsRune(label, '\x1b') {
		label = ansi.Strip(label)
	}
	if strings.ContainsRune(name, '\x1b') {
		name = ansi.Strip(name)
	}
	return ranker.Candidate{ID: id, Fields: []string{label, name}}
}

func appendMentionEfforts(out []ranker.Candidate, m *rpc.Model, prefix string, models []rpc.Model) []ranker.Candidate {
	for _, option := range m.SupportedReasoningEfforts {
		effort := option.ReasoningEffort
		if !strings.HasPrefix(effort, prefix) || !slices.Contains([]string{"auto", "low", "medium", "high", "xhigh", "max"}, effort) {
			continue
		}
		id := m.ID + ":" + effort
		if !slices.ContainsFunc(models, func(other rpc.Model) bool { return other.ID == id }) {
			out = append(out, modelCandidate(id, m.DisplayName))
		}
	}
	return out
}

func mentionModels(env frame, query string) []ranker.Candidate {
	ep, ok := activeEndpoint(env)
	if !ok {
		return nil
	}
	base, prefix, suffix := strings.CutLast(query, ":")
	index := -1
	if suffix {
		index = slices.IndexFunc(ep.Models, func(m rpc.Model) bool { return !m.Hidden && m.ID == base })
	}
	candidates := make([]ranker.Candidate, 0, len(ep.Models))
	for i := range ep.Models {
		m := &ep.Models[i]
		if m.Hidden {
			continue
		}
		if index < 0 || strings.HasPrefix(m.ID, query) {
			candidates = append(candidates, modelCandidate(m.ID, m.DisplayName))
		}
	}
	if index >= 0 {
		return appendMentionEfforts(candidates, &ep.Models[index], strings.ToLower(prefix), ep.Models)
	}
	return candidates
}

func (c *completion) appendModelCompletionItems(out []completionItem, env frame, spec mentionSpec) []completionItem {
	candidates := mentionModels(env, spec.modelQuery)
	if spec.modelsOnly && len(c.roles) > 0 && !strings.Contains(spec.modelQuery, ":") {
		candidates = slices.Concat(c.roles, candidates)
	}
	limit := fileRowLimit
	if !spec.modelsOnly {
		limit = modelRowLimit
	}
	for _, match := range ranker.Rank(spec.modelQuery, candidates, limit) {
		if !spec.modelsOnly && match.Score < modelSubstring {
			break
		}
		candidate := candidates[match.Index]
		name := candidate.Fields[1]
		if name == candidate.Fields[0] {
			name = ""
		}
		out = append(out, completionItem{primary: candidate.Fields[0], secondary: name, insert: candidate.ID, model: true, match: match})
	}
	return out
}

func (c *completion) heading() string {
	models := 0
	for _, item := range c.shown {
		if item.model {
			models++
		}
	}
	switch {
	case models == 0:
		return labelFiles
	case models == len(c.shown):
		return "Models"
	default:
		return "Files and models"
	}
}
