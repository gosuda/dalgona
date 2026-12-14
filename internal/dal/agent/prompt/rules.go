package prompt

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	maxRuleFiles      = 32
	maxRuleFileBytes  = 8 * 1024
	maxRuleTotalBytes = 32 * 1024
)

type ruleDoc struct {
	path    string
	trigger string
	globs   []string
	body    string
}

type TriggerRule struct {
	Name   string
	Phrase string
	Body   string
}

func TriggerRules(home, cwd string) []TriggerRule {
	var root string
	if cwd != "" {
		cwd = resolveClean(cwd)
		root = resolveClean(repositoryRoot(cwd))
	}
	var rules []TriggerRule
	for _, doc := range collectRules(home, root, cwd) {
		if doc.trigger == "" {
			continue
		}
		base := filepath.Base(doc.path)
		rules = append(rules, TriggerRule{
			Name:   strings.TrimSuffix(base, filepath.Ext(base)),
			Phrase: doc.trigger,
			Body:   wrapInstruction(doc.path, doc.body),
		})
		if len(rules) == 8 {
			break
		}
	}
	return rules
}

func alwaysOnRules(home, wsRoot, cwd string) string {
	docs := collectRules(home, wsRoot, cwd)
	var sections []string
	total := 0
	for _, doc := range docs {
		if doc.trigger != "" || len(doc.globs) > 0 || doc.body == "" {
			continue
		}
		if total+len(doc.body) > maxRuleTotalBytes {
			break
		}
		total += len(doc.body)
		sections = append(sections, wrapInstruction(doc.path, doc.body))
	}
	return strings.Join(sections, "\n\n")
}

func matchedPathRules(wsRoot, relPath string, seen map[string]bool) (string, []string) {
	slashRel := filepath.ToSlash(relPath)
	docs := loadRulesDir(wsRoot, filepath.Join(wsRoot, ".dalgona", "rules"))
	var sections []string
	var added []string
	total := 0
	for _, doc := range docs {
		if doc.trigger != "" || len(doc.globs) == 0 || seen[doc.path] || !matchesAnyRuleGlob(doc.globs, slashRel) {
			continue
		}
		if total+len(doc.body) > maxRuleTotalBytes {
			break
		}
		seen[doc.path] = true
		total += len(doc.body)
		added = append(added, doc.path)
		sections = append(sections, wrapInstruction(doc.path, doc.body))
	}
	return strings.Join(sections, "\n\n"), added
}

func collectRules(home, wsRoot, cwd string) []ruleDoc {
	var out []ruleDoc
	seen := make(map[string]bool)
	appendUniqueRules := func(items []ruleDoc) {
		for _, item := range items {
			if seen[item.path] {
				continue
			}
			seen[item.path] = true
			out = append(out, item)
		}
	}
	if home != "" {
		if resolvedHome, err := filepath.EvalSymlinks(filepath.Clean(home)); err == nil {
			appendUniqueRules(loadRulesDir(resolvedHome, filepath.Join(resolvedHome, "rules")))
		}
	}
	if wsRoot != "" {
		appendUniqueRules(loadRulesDir(wsRoot, filepath.Join(wsRoot, ".dalgona", "rules")))
	}
	if cwd != "" && cwd != wsRoot {
		appendUniqueRules(loadRulesDir(cwd, filepath.Join(cwd, ".dalgona", "rules")))
	}
	if len(out) > maxRuleFiles {
		return out[:maxRuleFiles]
	}
	return out
}

func loadRulesDir(root, dir string) []ruleDoc {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	docs := make([]ruleDoc, 0, min(len(entries), maxRuleFiles))
	for _, entry := range entries {
		if len(docs) >= maxRuleFiles || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		resolved, ok := regularWorkspaceFile(root, filepath.Join(dir, entry.Name()))
		if !ok {
			continue
		}
		raw, ok := readCapped(resolved, maxRuleFileBytes)
		if !ok {
			continue
		}
		doc := parseRuleDocument(raw)
		if doc.body == "" {
			continue
		}
		doc.path = resolved
		docs = append(docs, doc)
	}
	return docs
}

func splitFrontmatter(raw string) (string, string, bool) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", strings.TrimSpace(normalized), false
	}
	header, body, found := strings.Cut(normalized[4:], "\n---\n")
	if !found {
		return "", strings.TrimSpace(normalized), false
	}
	return header, strings.TrimSpace(body), true
}

func parseRuleDocument(raw string) ruleDoc {
	header, body, ok := splitFrontmatter(raw)
	if !ok {
		return ruleDoc{body: body}
	}
	trigger, ok := parseTrigger(header)
	if !ok {
		return ruleDoc{}
	}
	return ruleDoc{trigger: trigger, globs: parseRuleGlobs(header), body: body}
}

func parseTrigger(header string) (string, bool) {
	var trigger string
	var paths bool
	for line := range strings.SplitSeq(header, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "paths", "globs":
			paths = true
		case "trigger":
			if !validTrigger(trigger, value) {
				return "", false
			}
			trigger = cleanFrontmatterScalar(value)
		default:
			if trigger != "" && strings.TrimLeft(line, " \t") != line {
				return "", false
			}
		}
	}
	return trigger, trigger == "" || !paths
}

func validTrigger(previous, value string) bool {
	raw := strings.TrimSpace(value)
	if previous != "" || raw == "" || strings.ContainsAny(raw[:1], "|>") {
		return false
	}
	if (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] != raw[0] {
		return false
	}
	phrase := cleanFrontmatterScalar(raw)
	return len(phrase) > 0 && len(phrase) <= 128 && !strings.ContainsRune(phrase, '\r')
}

func parseRuleGlobs(header string) []string {
	var globs []string
	inList := false
	for line := range strings.SplitSeq(header, "\n") {
		globs = append(globs, parseRuleGlobLine(strings.TrimSpace(line), &inList)...)
	}
	return globs
}

func parseRuleGlobLine(trimmed string, inList *bool) []string {
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return nil
	}
	if !strings.HasPrefix(trimmed, "-") {
		return parseRuleGlobKey(trimmed, inList)
	}
	if !*inList {
		return nil
	}
	if item := cleanFrontmatterScalar(strings.TrimPrefix(trimmed, "-")); item != "" {
		return []string{item}
	}
	return nil
}

func parseRuleGlobKey(trimmed string, inList *bool) []string {
	key, val, ok := strings.Cut(trimmed, ":")
	if !ok {
		return nil
	}
	k := strings.ToLower(strings.TrimSpace(key))
	*inList = k == "paths" || k == "globs"
	if !*inList {
		return nil
	}
	return parseInlineList(val)
}

func parseInlineList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	trimmed = strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
	var out []string
	for part := range strings.SplitSeq(trimmed, ",") {
		if item := cleanFrontmatterScalar(part); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func cleanFrontmatterScalar(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 && ((trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"') || (trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'')) {
		return trimmed[1 : len(trimmed)-1]
	}
	return trimmed
}

func matchesAnyRuleGlob(globs []string, rel string) bool {
	for _, g := range globs {
		if matchRuleGlob(filepath.ToSlash(strings.TrimPrefix(g, "./")), rel) {
			return true
		}
	}
	return false
}

func matchRuleGlob(pattern, target string) bool {
	return matchPathSegments(strings.Split(pattern, "/"), strings.Split(target, "/"))
}

func matchPathSegments(pattern, target []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			return matchDoublestar(pattern[1:], target)
		}
		if len(target) == 0 {
			return false
		}
		matched, err := path.Match(pattern[0], target[0])
		if err != nil || !matched {
			return false
		}
		pattern, target = pattern[1:], target[1:]
	}
	return len(target) == 0
}

func matchDoublestar(rest, target []string) bool {
	if len(rest) == 0 {
		return true
	}
	for i := 0; i <= len(target); i++ {
		if matchPathSegments(rest, target[i:]) {
			return true
		}
	}
	return false
}
