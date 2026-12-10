package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/textdiff"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type approvalFilesEditor struct {
	files []tool.FileChange
}

func (approvalFilesEditor) Spec() tool.Spec {
	return tool.Spec{Name: "edit_probe", Description: "probe editor", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (approvalFilesEditor) Class() tool.Class { return tool.ClassEdit }

func (approvalFilesEditor) Run(context.Context, tool.Call, tool.Env) (tool.Result, error) {
	return tool.Result{Output: []byte("ran"), OK: true}, nil
}

func (e approvalFilesEditor) Plan(context.Context, tool.Call, tool.Env) (tool.Plan, error) {
	return tool.Plan{
		Files: e.files,
		Apply: func(context.Context) (tool.Result, error) {
			return tool.Result{Output: []byte("applied"), OK: true}, nil
		},
	}, nil
}

func captureApprovalFiles(t *testing.T, changes []tool.FileChange) []ApprovalFile {
	t.Helper()
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, withApproval(config.ApprovalAsk), func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{approvalFilesEditor{files: changes}}, nil
		}
	})
	h.model.push(calls(call{id: "e1", name: "edit_probe", args: `{}`}), text("done"))
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	h.submit(thread, "edit")
	prompt := nextApprovalPrompt(t, updates)
	if err := thread.Answer(prompt.RequestID, ReplyDecline); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	h.waitIdle(thread)
	return prompt.Files
}

func TestApprovalFilesMarkAdded(t *testing.T) {
	t.Parallel()
	files := captureApprovalFiles(t, []tool.FileChange{
		{Path: "new.txt", PostSHA: "b", Post: []byte("hi")},
	})
	if len(files) != 1 {
		t.Fatalf("files = %+v, want 1", files)
	}
	added := files[0]
	if !added.Added || added.Deleted || added.Pre != nil || string(added.Post) != "hi" {
		t.Fatalf("added file = %+v, want Added with the post-image only", added)
	}
}

func TestApprovalFilesMarkDeleted(t *testing.T) {
	t.Parallel()
	files := captureApprovalFiles(t, []tool.FileChange{
		{Path: "gone.txt", PreSHA: "a", Pre: []byte("bye")},
	})
	if len(files) != 1 {
		t.Fatalf("files = %+v, want 1", files)
	}
	deleted := files[0]
	if deleted.Added || !deleted.Deleted || string(deleted.Pre) != "bye" || deleted.Post != nil {
		t.Fatalf("deleted file = %+v, want Deleted with the pre-image only", deleted)
	}
}

func TestApprovalFilesMaskSecrets(t *testing.T) {
	t.Parallel()
	files := captureApprovalFiles(t, []tool.FileChange{
		{
			Path:    "edit.txt",
			PreSHA:  "a",
			PostSHA: "b",
			Pre:     []byte("old token-abcdefgh1234\n"),
			Post:    []byte("new token-zyxwvuts9876\n"),
		},
	})
	if len(files) != 1 {
		t.Fatalf("files = %+v, want 1", files)
	}
	if pre := files[0].Pre; bytes.Contains(pre, []byte("token-abcdefgh1234")) || !bytes.Contains(pre, []byte("{{secret:")) {
		t.Fatalf("pre = %q, want the pre-image secret masked", pre)
	}
	if post := files[0].Post; bytes.Contains(post, []byte("token-zyxwvuts9876")) || !bytes.Contains(post, []byte("{{secret:")) {
		t.Fatalf("post = %q, want the post-image secret masked", post)
	}
}

func TestApprovalFilesOmitLargeSide(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		preSize  int
		postSize int
		tooLarge bool
	}{
		{"pre at limit", textdiff.Limit, 1, false},
		{"pre above limit", textdiff.Limit + 1, 1, true},
		{"post at limit", 1, textdiff.Limit, false},
		{"post above limit", 1, textdiff.Limit + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pre := bytes.Repeat([]byte("a"), tc.preSize)
			post := bytes.Repeat([]byte("x"), tc.postSize)
			files := captureApprovalFiles(t, []tool.FileChange{
				{Path: "big.txt", PreSHA: "a", PostSHA: "b", Pre: pre, Post: post},
			})
			if len(files) != 1 {
				t.Fatalf("files = %+v, want 1", files)
			}
			got := files[0]
			if got.TooLarge != tc.tooLarge {
				t.Fatalf("TooLarge = %v, want %v", got.TooLarge, tc.tooLarge)
			}
			if tc.tooLarge {
				assertApprovalBytesOmitted(t, got.Pre, got.Post)
			} else if !bytes.Equal(got.Pre, pre) || !bytes.Equal(got.Post, post) {
				t.Fatal("file at limit did not retain both approval sides")
			}
		})
	}
}

func assertApprovalBytesOmitted(t *testing.T, pre, post []byte) {
	t.Helper()
	if pre != nil || post != nil {
		t.Fatal("oversized file retained approval bytes")
	}
}
