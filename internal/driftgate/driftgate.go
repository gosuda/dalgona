package driftgate

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type Finding struct {
	Check  string
	File   string
	Line   int
	Symbol string
	Want   string
	Got    string
}

func (f Finding) String() string {
	if f.Line > 0 {
		return fmt.Sprintf("[%s] %s:%d: %s: want %s, got %s", f.Check, f.File, f.Line, f.Symbol, f.Want, f.Got)
	}
	return fmt.Sprintf("[%s] %s: %s: want %s, got %s", f.Check, f.File, f.Symbol, f.Want, f.Got)
}

func CheckAll(root string) []Finding {
	var out []Finding
	out = append(out, CheckCIToolchain(root)...)
	out = append(out, CheckConfigBijection(root)...)
	out = append(out, CheckProviderBijection(root)...)
	out = append(out, CheckCommandParity(root)...)
	out = append(out, CheckStarlarkPluginSurface(root)...)
	out = append(out, CheckDesignTokenBijection(root)...)
	out = append(out, checkUILanguage(root)...)
	out = append(out, CheckRPCSchemaBijection(root)...)
	sortFindings(out)
	return out
}

func sortFindings(findings []Finding) {
	slices.SortFunc(findings, func(a, b Finding) int {
		return cmp.Or(
			cmp.Compare(a.Check, b.Check),
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Symbol, b.Symbol),
			cmp.Compare(a.Want, b.Want),
			cmp.Compare(a.Got, b.Got),
		)
	})
}

func readRepoFile(root, rel string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n"), nil
}

func missingFileFinding(check, rel string, err error) Finding {
	return Finding{
		Check:  check,
		File:   rel,
		Symbol: "file",
		Want:   "readable file",
		Got:    err.Error(),
	}
}

func tableCells(line string) []string {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "|") {
		return nil
	}
	parts := strings.Split(trimmed, "|")
	if len(parts) > 0 && parts[0] == "" {
		parts = parts[1:]
	}
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	out := make([]string, len(parts))
	for i, part := range parts {
		out[i] = strings.TrimSpace(part)
	}
	return out
}

func isSeparatorRow(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		if strings.Trim(cell, "-:") != "" {
			return false
		}
	}
	return true
}

func stripBackticks(s string) string {
	return strings.TrimSpace(strings.Trim(s, "`"))
}
