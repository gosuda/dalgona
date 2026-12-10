package daltoki

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type ScopeVerdict string

const (
	ScopeInScope            ScopeVerdict = "in_scope"
	ScopeNeedsClarification ScopeVerdict = "needs_clarification"
	ScopeOutOfScope         ScopeVerdict = "out_of_scope"

	charterFileLimit   = 256 << 10
	minScopeBodyLength = 20
)

type Charter struct {
	Soul       string
	Invariants string
	Taste      string
}

type IssueScopeInput struct {
	Repository github.Repository
	Number     int64
	Title      string
	Body       string
	Labels     []string
}

type ScopeEvaluation struct {
	Verdict      ScopeVerdict `json:"verdict"`
	Summary      string       `json:"summary"`
	CharterRefs  []string     `json:"charterRefs,omitempty"`
	Reasons      []string     `json:"reasons,omitempty"`
	Questions    []string     `json:"questions,omitempty"`
	DraftComment string       `json:"draftComment,omitempty"`
}

type scopeRule struct {
	refs     []string
	reason   string
	patterns []string
}

var outOfScopeRules = []scopeRule{
	{
		refs:     []string{"SOUL.md", "INVARIANTS.md"},
		reason:   "provider client-identity or tool-attestation spoofing is refused",
		patterns: []string{"spoof", "forge client identity", "fake attestation", "claude subprocess"},
	},
	{
		refs:     []string{"SOUL.md", "INVARIANTS.md"},
		reason:   "silent mid-stream or post-delta credential and model switching is refused",
		patterns: []string{"mid-stream switch", "post-delta fallback", "switch model mid-turn", "switch credential mid-stream"},
	},
	{
		refs:     []string{"SOUL.md", "INVARIANTS.md", "TASTE.md"},
		reason:   "idle ambient animation, raw header token counts, ASCII crack art, and 4-hue rainbow keywords violate surface physics",
		patterns: []string{"ambient animation", "raw token count", "ascii crack", "rainbow keyword", "4-hue keyword"},
	},
	{
		refs:     []string{"INVARIANTS.md"},
		reason:   "core dal must not import internal/dalgona, headless binaries must not import gioui, and copyleft grammars are banned",
		patterns: []string{"import internal/dalgona", "gioui in cmd/dal", "gioui in dal", "copyleft grammar"},
	},
	{
		refs:     []string{"SOUL.md", "TASTE.md"},
		reason:   "compatibility shims and speculative option toggles violate opinionated defaults",
		patterns: []string{"compatibility shim", "compat shim", "legacy alias", "option toggle to bypass", "speculative toggle"},
	},
	{
		refs:     []string{"INVARIANTS.md"},
		reason:   "automated edits to .github/workflows files are prohibited",
		patterns: []string{".github/workflows"},
	},
}

func LoadCharter(dir string) (Charter, error) {
	if strings.TrimSpace(dir) == "" {
		return Charter{}, errors.New("daltoki: charter directory is required")
	}
	soul, err := readCharterDoc(dir, "SOUL.md")
	if err != nil {
		return Charter{}, err
	}
	invariants, err := readCharterDoc(dir, "INVARIANTS.md")
	if err != nil {
		return Charter{}, err
	}
	taste, err := readCharterDoc(dir, "TASTE.md")
	if err != nil {
		return Charter{}, err
	}
	return Charter{Soul: soul, Invariants: invariants, Taste: taste}, nil
}

func readCharterDoc(dir, name string) (string, error) {
	file, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return "", fmt.Errorf("daltoki: read %s: %w", name, err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, charterFileLimit+1))
	if err != nil {
		return "", fmt.Errorf("daltoki: read %s: %w", name, err)
	}
	if len(raw) > charterFileLimit {
		return "", fmt.Errorf("daltoki: %s exceeds %d bytes", name, charterFileLimit)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "", fmt.Errorf("daltoki: %s is empty", name)
	}
	return text, nil
}

func EvaluateIssueScope(input IssueScopeInput, charter Charter) (ScopeEvaluation, error) {
	if err := validateCharter(charter); err != nil {
		return ScopeEvaluation{}, err
	}
	combined := strings.ToLower(strings.TrimSpace(input.Title) + "\n" + strings.TrimSpace(input.Body))
	if reasons, refs := matchOutOfScope(combined); len(reasons) > 0 {
		eval := ScopeEvaluation{
			Verdict:     ScopeOutOfScope,
			Summary:     "This request conflicts with the repository charter and invariants.",
			CharterRefs: refs,
			Reasons:     reasons,
		}
		eval.DraftComment = FormatScopeDraft(eval)
		return eval, nil
	}
	if questions := clarificationQuestions(input); len(questions) > 0 {
		eval := ScopeEvaluation{
			Verdict:     ScopeNeedsClarification,
			Summary:     "More detail is needed to confirm the concrete user task before scoping work.",
			CharterRefs: []string{"TASTE.md"},
			Questions:   questions,
		}
		eval.DraftComment = FormatScopeDraft(eval)
		return eval, nil
	}
	eval := ScopeEvaluation{
		Verdict:     ScopeInScope,
		Summary:     "This issue states a concrete task consistent with the charter and invariants.",
		CharterRefs: []string{"SOUL.md", "INVARIANTS.md", "TASTE.md"},
	}
	eval.DraftComment = FormatScopeDraft(eval)
	return eval, nil
}

func validateCharter(charter Charter) error {
	if strings.TrimSpace(charter.Soul) == "" || strings.TrimSpace(charter.Invariants) == "" || strings.TrimSpace(charter.Taste) == "" {
		return errors.New("daltoki: SOUL.md, INVARIANTS.md, and TASTE.md are required")
	}
	return nil
}

func matchOutOfScope(text string) ([]string, []string) {
	var reasons []string
	var refs []string
	for _, rule := range outOfScopeRules {
		if !containsAnyPattern(text, rule.patterns) {
			continue
		}
		reasons = append(reasons, rule.reason)
		for _, ref := range rule.refs {
			if !slices.Contains(refs, ref) {
				refs = append(refs, ref)
			}
		}
	}
	return reasons, refs
}

func containsAnyPattern(text string, patterns []string) bool {
	for _, pattern := range patterns {
		if strings.Contains(text, pattern) {
			return true
		}
	}
	return false
}

func clarificationQuestions(input IssueScopeInput) []string {
	var questions []string
	if strings.TrimSpace(input.Title) == "" {
		questions = append(questions, "Provide a concise issue title naming the affected behavior.")
	}
	if len(strings.TrimSpace(input.Body)) < minScopeBodyLength {
		questions = append(questions, "Describe the concrete user task, affected product (dal or dalgona), and expected behavior.")
	}
	return questions
}

func validScopeVerdict(verdict ScopeVerdict) bool {
	return verdict == ScopeInScope || verdict == ScopeNeedsClarification || verdict == ScopeOutOfScope
}

func ParseScopeVerdict(raw string) (ScopeEvaluation, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return ScopeEvaluation{}, errors.New("daltoki: scope verdict is not a JSON object")
	}
	var eval ScopeEvaluation
	if err := json.Unmarshal([]byte(trimmed), &eval); err != nil {
		return ScopeEvaluation{}, fmt.Errorf("daltoki: decode scope verdict: %w", err)
	}
	if !validScopeVerdict(eval.Verdict) || strings.TrimSpace(eval.Summary) == "" {
		return ScopeEvaluation{}, errors.New("daltoki: invalid scope verdict")
	}
	return eval, nil
}

func FormatScopeDraft(eval ScopeEvaluation) string {
	var out strings.Builder
	out.WriteString("Scope verdict: `")
	out.WriteString(string(eval.Verdict))
	out.WriteString("`\n\n")
	out.WriteString(strings.TrimSpace(eval.Summary))
	appendBulletSection(&out, "Charter references", eval.CharterRefs)
	appendBulletSection(&out, "Findings", eval.Reasons)
	appendBulletSection(&out, "Questions", eval.Questions)
	if extra := strings.TrimSpace(eval.DraftComment); extra != "" && !strings.HasPrefix(extra, "Scope verdict:") {
		out.WriteString("\n\n")
		out.WriteString(extra)
	}
	return boundedText(strings.TrimSpace(out.String()), draftBodyLimit)
}

func appendBulletSection(out *strings.Builder, heading string, items []string) {
	if len(items) == 0 {
		return
	}
	out.WriteString("\n\n")
	out.WriteString(heading)
	out.WriteString(":\n")
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		out.WriteString("- ")
		out.WriteString(trimmed)
		out.WriteByte('\n')
	}
}

func (s *Service) EvaluateIssueScope(ctx context.Context, input IssueScopeInput, workspace string) (ScopeEvaluation, error) {
	if err := ctx.Err(); err != nil {
		return ScopeEvaluation{}, err
	}
	charter, err := LoadCharter(workspace)
	if err != nil {
		return ScopeEvaluation{}, err
	}
	return EvaluateIssueScope(input, charter)
}
