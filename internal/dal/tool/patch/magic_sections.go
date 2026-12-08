package patch

import (
	"fmt"
	"regexp"
	"strings"
)

type magicRun struct {
	path string
	text string
}

type magicSection struct {
	path   string
	change string
}

var (
	magicPathHeaderRE   = regexp.MustCompile(`^# +(\S.*?)\s*$`)
	magicSectionFenceRE = regexp.MustCompile("^[\t ]*(`{3,}|~{3,})(.*)$")
)

func updateMagicFence(line, openFence string) string {
	m := magicSectionFenceRE.FindStringSubmatch(line)
	if m == nil {
		return openFence
	}
	marker, info := m[1], strings.TrimSpace(m[2])
	if openFence == "" {
		if marker[0] == '`' && strings.Contains(info, "`") {
			return ""
		}
		return marker
	}
	if strings.HasPrefix(marker, openFence) && info == "" {
		return ""
	}
	return openFence
}

func splitMagicSections(input string) ([]magicRun, string) {
	normalized := strings.ReplaceAll(input, "\r\n", "\n")
	var runs []magicRun
	var outside strings.Builder
	current := -1
	openFence := ""
	for line := range strings.SplitSeq(normalized, "\n") {
		if openFence == "" {
			if m := magicPathHeaderRE.FindStringSubmatch(line); m != nil {
				runs = append(runs, magicRun{path: m[1]})
				current = len(runs) - 1
				continue
			}
		}
		openFence = updateMagicFence(line, openFence)
		if current >= 0 {
			runs[current].text += line + "\n"
		} else {
			outside.WriteString(line)
		}
	}
	return runs, outside.String()
}

func parseMagicInput(input string) ([]magicSection, error) {
	runs, outside := splitMagicSections(input)
	if len(runs) == 0 {
		return nil, fmt.Errorf("patch: give one `# path` line followed by its changes per file")
	}
	if strings.TrimSpace(outside) != "" {
		return nil, fmt.Errorf("patch: every change belongs to a file: put it under that file's `# path` line")
	}
	order := make([]string, 0, len(runs))
	bodies := make(map[string][]string, len(runs))
	for _, run := range runs {
		if _, exists := bodies[run.path]; !exists {
			order = append(order, run.path)
		}
		if trimmed := strings.TrimSpace(run.text); trimmed != "" {
			bodies[run.path] = append(bodies[run.path], trimmed)
		}
	}
	sections := make([]magicSection, 0, len(order))
	for _, path := range order {
		change := strings.Join(bodies[path], "\n\n")
		if change == "" {
			return nil, fmt.Errorf("patch: no change is described for %s", path)
		}
		sections = append(sections, magicSection{path: path, change: change})
	}
	return sections, nil
}

func parseMagic(input string) ([]edit, error) {
	sections, err := parseMagicInput(input)
	if err != nil {
		return nil, err
	}
	edits := make([]edit, len(sections))
	for i, sec := range sections {
		edits[i] = edit{kind: editChange, index: i, path: sec.path, body: sec.change}
	}
	return edits, nil
}
