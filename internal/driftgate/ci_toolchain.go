package driftgate

import (
	"fmt"
	"strings"
)

const (
	checkCIToolchain = "ci-toolchain"
	ciWorkflowRel    = ".github/workflows/ci.yml"
	webToolchainRel  = "docs/dalgona/decisions/web-toolchain.md"
)

type lineValue struct {
	line  int
	value string
}

func CheckCIToolchain(root string) []Finding {
	ciText, err := readRepoFile(root, ciWorkflowRel)
	if err != nil {
		return []Finding{missingFileFinding(checkCIToolchain, ciWorkflowRel, err)}
	}
	docText, err := readRepoFile(root, webToolchainRel)
	if err != nil {
		return []Finding{missingFileFinding(checkCIToolchain, webToolchainRel, err)}
	}
	ciNodes := parseCINodeVersions(ciText)
	docNodes := parseDocNodeVersions(docText)
	var out []Finding
	if len(ciNodes) == 0 {
		out = append(out, Finding{Check: checkCIToolchain, File: ciWorkflowRel, Symbol: "node-version", Want: "at least one pin", Got: "none"})
	}
	if len(docNodes) == 0 {
		out = append(out, Finding{Check: checkCIToolchain, File: webToolchainRel, Symbol: "Node.js", Want: "one table row", Got: "none"})
	}
	if len(docNodes) > 1 {
		out = append(out, Finding{Check: checkCIToolchain, File: webToolchainRel, Line: docNodes[1].line, Symbol: "Node.js", Want: "one table row", Got: fmt.Sprintf("%d rows", len(docNodes))})
	}
	if len(out) > 0 {
		sortFindings(out)
		return out
	}
	want := docNodes[0].value
	for _, found := range ciNodes {
		if found.value != want {
			out = append(out, Finding{
				Check:  checkCIToolchain,
				File:   ciWorkflowRel,
				Line:   found.line,
				Symbol: "node-version",
				Want:   want,
				Got:    found.value,
			})
		}
	}
	sortFindings(out)
	return out
}

func parseCINodeVersions(text string) []lineValue {
	var out []lineValue
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "node-version:") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "node-version:"))
		if idx := strings.IndexByte(rest, '#'); idx >= 0 {
			rest = strings.TrimSpace(rest[:idx])
		}
		rest = strings.Trim(rest, `"'`)
		if rest != "" {
			out = append(out, lineValue{line: i + 1, value: rest})
		}
	}
	return out
}

func parseDocNodeVersions(text string) []lineValue {
	var out []lineValue
	for i, raw := range strings.Split(text, "\n") {
		cells := tableCells(raw)
		if len(cells) < 2 || isSeparatorRow(cells) {
			continue
		}
		if strings.HasPrefix(cells[0], "Node.js") {
			out = append(out, lineValue{line: i + 1, value: stripBackticks(cells[1])})
		}
	}
	return out
}
