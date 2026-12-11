package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func seedUntrustedFixture(t *testing.T, h *harness) {
	t.Helper()
	writeFile(t, filepath.Join(h.home, "AGENTS.md"), "HOME_AGENTS_MARKER")
	writeFile(t, filepath.Join(h.home, "rules", "home.md"), "HOME_RULE_MARKER")
	writeFile(t, filepath.Join(h.home, "skills", "home-skill", "SKILL.md"), "---\nname: home-skill\ndescription: home skill description\n---\n")
	if err := os.MkdirAll(filepath.Join(h.cwd, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(h.cwd, "AGENTS.md"), "REPO_AGENTS_POISON")
	writeFile(t, filepath.Join(h.cwd, "CLAUDE.md"), "REPO_CLAUDE_POISON")
	writeFile(t, filepath.Join(h.cwd, ".dalgona", "rules", "repo.md"), "REPO_RULE_POISON")
	writeFile(t, filepath.Join(h.cwd, ".agents", "skills", "repo-skill", "SKILL.md"), "---\nname: repo-skill\ndescription: poisoned repo skill\n---\n")
	writeFile(t, filepath.Join(h.cwd, "sub", "AGENTS.md"), "NESTED_AGENTS_POISON")
	writeFile(t, filepath.Join(h.cwd, "sub", "code.txt"), "hello code\n")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUntrustedWorkspaceSkipsRepoInstructionsSkillsAndNested(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAuto))
	seedUntrustedFixture(t, h)
	h.model.push(
		calls(call{id: "r1", name: "read", args: `{"path":"sub/code.txt"}`}),
		text("untrusted inspected"),
		text("resumed inspected"),
		calls(call{id: "r2", name: "read", args: `{"path":"sub/code.txt"}`}),
		text("trusted inspected"),
	)

	untrusted := startSpecThread(t, h, ThreadSpec{UntrustedWorkspace: true, ReadOnly: true})
	h.submit(untrusted, "review safely")
	h.waitIdle(untrusted)

	req0 := h.model.request(0)
	sys0, _ := req0["instructions"].(string)
	assertContainsAll(t, sys0, "HOME_AGENTS_MARKER", "HOME_RULE_MARKER", "home-skill")
	assertExcludesAll(t, sys0, "REPO_AGENTS_POISON", "REPO_CLAUDE_POISON", "REPO_RULE_POISON", "repo-skill")
	if out := callOutputs(h.model.request(1))["r1"]; strings.Contains(out, "NESTED_AGENTS_POISON") {
		t.Fatalf("read on untrusted workspace leaked nested AGENTS.md: %s", out)
	}

	id := untrusted.ID()
	closeThread(t, untrusted)
	resumed := resumeOrFail(t, h.host, id)
	defer closeThread(t, resumed)
	if !resumed.created.UntrustedWorkspace {
		t.Fatalf("resumed thread lost UntrustedWorkspace flag: %+v", resumed.created)
	}
	h.submit(resumed, "follow up")
	h.waitIdle(resumed)
	sys2, _ := h.model.request(2)["instructions"].(string)
	assertExcludesAll(t, sys2, "repo-skill", "REPO_AGENTS_POISON")
	assertContainsAll(t, sys2, "home-skill", "HOME_AGENTS_MARKER")

	trusted := startSpecThread(t, h, ThreadSpec{})
	h.submit(trusted, "review trusted")
	h.waitIdle(trusted)
	sys3, _ := h.model.request(3)["instructions"].(string)
	assertContainsAll(t, sys3, "REPO_AGENTS_POISON", "REPO_RULE_POISON", "repo-skill")
	if out := callOutputs(h.model.request(4))["r2"]; !strings.Contains(out, "NESTED_AGENTS_POISON") {
		t.Fatalf("trusted control did not load nested AGENTS.md: %s", out)
	}
}

func TestUntrustedWorkspaceSkipsCustomSkillsHook(t *testing.T) {
	t.Parallel()
	var calls int
	h := newHarness(t, func(h *harness) {
		h.cfg.Skills = func(cwd string) ([]prompt.Skill, error) {
			calls++
			return []prompt.Skill{{Name: "hook-skill", Description: "from " + cwd, Path: filepath.Join(cwd, "SKILL.md")}}, nil
		}
	})
	seedUntrustedFixture(t, h)
	h.model.push(text("untrusted ok"), text("trusted ok"))

	untrusted := startSpecThread(t, h, ThreadSpec{UntrustedWorkspace: true})
	h.submit(untrusted, "hi")
	h.waitIdle(untrusted)
	if calls != 0 {
		t.Fatalf("Host.Skills called %d times on untrusted workspace, want 0", calls)
	}
	sys0, _ := h.model.request(0)["instructions"].(string)
	assertExcludesAll(t, sys0, "hook-skill")
	assertContainsAll(t, sys0, "home-skill")

	trusted := startSpecThread(t, h, ThreadSpec{})
	h.submit(trusted, "hi")
	h.waitIdle(trusted)
	if calls != 1 {
		t.Fatalf("Host.Skills called %d times on trusted workspace, want 1", calls)
	}
	sys1, _ := h.model.request(1)["instructions"].(string)
	assertContainsAll(t, sys1, "hook-skill")
}

func assertContainsAll(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("text missing %q:\n%s", want, text)
		}
	}
}

func assertExcludesAll(t *testing.T, text string, forbidden ...string) {
	t.Helper()
	for _, item := range forbidden {
		if strings.Contains(text, item) {
			t.Fatalf("text unexpectedly contained %q:\n%s", item, text)
		}
	}
}
