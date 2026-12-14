package prompt_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
)

func TestTriggerRulesParseAndStayOutOfPrompt(t *testing.T) {
	t.Parallel()
	home, cwd := t.TempDir(), t.TempDir()
	for i, value := range []string{"", strings.Repeat("é", 65), "|\n  first\n  second", "'first\nsecond'", "first\n  second", "bad\npaths: [*.go]", "bad\npaths: []"} {
		writeTestFile(t, filepath.Join(cwd, ".dalgona/rules", fmt.Sprintf("bad%d.md", i)), "---\ntrigger: "+value+"\n---\nprivate")
	}
	writeTestFile(t, filepath.Join(home, "rules/home.md"), "---\ntrigger: 'a.*b'\n---\nprivate home")
	for i := range 8 {
		writeTestFile(t, filepath.Join(cwd, ".dalgona/rules", fmt.Sprintf("ok%d.md", i)), "---\ntrigger: "+strings.Repeat("é", 64)+"\n---\nprivate project")
	}
	writeTestFile(t, filepath.Join(cwd, "main.go"), "package main")
	nested, _ := prompt.Nested(cwd, "main.go", make(map[string]bool))
	if strings.Contains(prompt.Instructions(home, cwd)+nested, "private") {
		t.Fatal("trigger body escaped into instructions or path rules")
	}
	checkTriggerSelection(t, prompt.TriggerRules(home, cwd))
}

func checkTriggerSelection(t *testing.T, rules []prompt.TriggerRule) {
	t.Helper()
	if len(rules) != 8 || rules[0].Name != "home" || rules[0].Phrase != "a.*b" || !strings.Contains(rules[0].Body, ">private home</instructions>") {
		t.Fatalf("home trigger or limit incorrect: %+v", rules)
	}
	for i, rule := range rules[1:] {
		if rule.Name != fmt.Sprintf("ok%d", i) || rule.Phrase != strings.Repeat("é", 64) {
			t.Fatalf("unexpected trigger: %+v", rule)
		}
	}
}
