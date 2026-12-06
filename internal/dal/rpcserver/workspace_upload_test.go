package rpcserver

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

type uploadProbe struct {
	t  *testing.T
	w  *workspaceWindow
	id string
}

func beginUpload(w *workspaceWindow, workspaceID, rel, total, digest string) (*uploadProbe, error) {
	w.t.Helper()
	var begun workspaceUploadBegun
	err := w.call("dalgona/workspace/write", map[string]any{
		"stage": "begin", "workspaceId": workspaceID, "path": rel, "expectedRevision": runner.WorkspaceAbsent,
		"total": total, "digest": digest, "operationId": rpc.NewOperationID(),
	}, &begun)
	if err == nil && (begun.UploadID == "" || begun.Offset != "0") {
		w.t.Fatalf("begin returned %+v, want an upload at offset 0", begun)
	}
	return &uploadProbe{t: w.t, w: w, id: begun.UploadID}, err
}

func (u *uploadProbe) chunk(offset, data string) (string, error) {
	u.t.Helper()
	var appended struct {
		Next string `json:"next"`
	}
	err := u.w.call("dalgona/workspace/write", map[string]any{
		"stage": "chunk", "uploadId": u.id, "offset": offset, "dataBase64": base64.StdEncoding.EncodeToString([]byte(data)),
	}, &appended)
	return appended.Next, err
}

func (u *uploadProbe) accept(offset, data, wantNext string) {
	u.t.Helper()
	if next, err := u.chunk(offset, data); err != nil || next != wantNext {
		u.t.Fatalf("chunk %q at %s returned next %q (%v), want %s", data, offset, next, err, wantNext)
	}
}

func (u *uploadProbe) refuse(offset, data string, want rpc.ErrorKind) {
	u.t.Helper()
	_, err := u.chunk(offset, data)
	refusedWith(u.t, err, want)
}

func (u *uploadProbe) commit() (workspaceMetadata, error) {
	u.t.Helper()
	var committed workspaceMetadataResult
	err := u.w.call("dalgona/workspace/write", map[string]any{"stage": "commit", "uploadId": u.id, "operationId": rpc.NewOperationID()}, &committed)
	return committed.Metadata, err
}

func (u *uploadProbe) abort() {
	u.t.Helper()
	var result struct {
		Aborted bool `json:"aborted"`
	}
	u.w.must("dalgona/workspace/write", map[string]any{"stage": "abort", "uploadId": u.id}, &result)
	if !result.Aborted {
		u.t.Fatal("abort result does not report aborted:true")
	}
}

const (
	abcdDigest     = "88d4266fd4e6338d13b845fcf289579d209c897823b9217da3e161936f031589"
	abcdefghDigest = "9c56cc51b374c3ba189210d5b6d4bf57790d351c96c47c02190ecf1e430635ab"
)

func TestWorkspaceUploadSequencesChunksAndVerifiesCommit(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		w := openWorkspaceWindow(t, r)
		workspaceID := w.open(startWorkspaceThread(t, r, r.cwd), "read", "write").WorkspaceID
		upload, err := beginUpload(w, workspaceID, "a.txt", "8", abcdefghDigest)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		upload.refuse("2", "cd", rpc.ErrorInvalidParams)
		upload.accept("0", "abcd", "4")
		upload.accept("0", "abcd", "4")
		upload.accept("1", "bc", "4")
		upload.refuse("0", "abcX", rpc.ErrorOperationConflict)
		upload.refuse("2", "cdef", rpc.ErrorOperationConflict)
		upload.refuse("6", "gh", rpc.ErrorInvalidParams)
		upload.refuse("4", "efghi", rpc.ErrorInvalidParams)
		upload.refuse("x", "efgh", rpc.ErrorInvalidParams)
		_, err = upload.commit()
		refusedWith(t, err, rpc.ErrorInvalidParams)
		requireWorkspaceAbsent(t, r.cwd, "a.txt")
		upload.accept("4", "efgh", "8")
		upload.accept("4", "efgh", "8")
		committed, err := upload.commit()
		if err != nil || committed.Name != "a.txt" || committed.Size != "8" {
			t.Fatalf("commit returned %+v (%v), want a.txt of 8 bytes", committed, err)
		}
		requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": "abcdefgh"})
		upload.refuse("0", "abcd", rpc.ErrorExpired)

		wrong, err := beginUpload(w, workspaceID, "b.txt", "4", abcdefghDigest)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		wrong.accept("0", "abcd", "4")
		_, err = wrong.commit()
		refusedWith(t, err, rpc.ErrorInvalidParams)
		requireWorkspaceAbsent(t, r.cwd, "b.txt")
		requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": "abcdefgh"})
	})
}

func TestWorkspaceUploadAbortFreesItsSlot(t *testing.T) {
	r := newRig(t, "")
	w := openWorkspaceWindow(t, r)
	workspaceID := w.open(startWorkspaceThread(t, r, r.cwd), "read", "write").WorkspaceID
	uploads := make([]*uploadProbe, 0, 4)
	for range 4 {
		upload, err := beginUpload(w, workspaceID, "a.txt", "4", abcdDigest)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		uploads = append(uploads, upload)
	}
	_, err := beginUpload(w, workspaceID, "a.txt", "4", abcdDigest)
	refusedWith(t, err, rpc.ErrorLimitExceeded)
	uploads[0].accept("0", "ab", "2")
	uploads[0].abort()
	uploads[0].abort()
	uploads[0].refuse("2", "cd", rpc.ErrorExpired)
	_, err = uploads[0].commit()
	refusedWith(t, err, rpc.ErrorExpired)
	refusedWith(t, w.call("dalgona/workspace/write", map[string]any{"stage": "abort", "uploadId": ""}, nil), rpc.ErrorInvalidParams)
	replacement, err := beginUpload(w, workspaceID, "a.txt", "4", abcdDigest)
	if err != nil {
		t.Fatalf("begin after an abort: %v", err)
	}
	_, err = beginUpload(w, workspaceID, "a.txt", "4", abcdDigest)
	refusedWith(t, err, rpc.ErrorLimitExceeded)
	replacement.accept("0", "abcd", "4")
	if _, err := replacement.commit(); err != nil {
		t.Fatalf("commit in the freed slot: %v", err)
	}
	requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": "abcd"})
}

func TestWorkspaceUploadQuotas(t *testing.T) {
	r := newRig(t, "")
	w := openWorkspaceWindow(t, r)
	workspaceID := w.open(startWorkspaceThread(t, r, r.cwd), "read", "write").WorkspaceID
	const mebibyte = 1 << 20

	_, err := beginUpload(w, workspaceID, "a.txt", "67108865", abcdDigest)
	refusedWith(t, err, rpc.ErrorInvalidParams)
	first, err := beginUpload(w, workspaceID, "a.txt", "67108864", abcdDigest)
	if err != nil {
		t.Fatalf("begin of 64 MiB: %v", err)
	}
	if _, secondErr := beginUpload(w, workspaceID, "b.txt", "67108864", abcdDigest); secondErr != nil {
		t.Fatalf("begin that stages exactly 128 MiB: %v", secondErr)
	}
	_, err = beginUpload(w, workspaceID, "c.txt", "1", abcdDigest)
	refusedWith(t, err, rpc.ErrorLimitExceeded)

	first.accept("0", strings.Repeat("a", mebibyte), "1048576")
	first.refuse("1048576", strings.Repeat("a", mebibyte+1), rpc.ErrorInvalidParams)
	first.abort()
	for _, name := range []string{"c.txt", "d.txt", "e.txt"} {
		if _, beginErr := beginUpload(w, workspaceID, name, "1", abcdDigest); beginErr != nil {
			t.Fatalf("begin %s after an abort freed 64 MiB: %v", name, beginErr)
		}
	}
	_, err = beginUpload(w, workspaceID, "f.txt", "1", abcdDigest)
	refusedWith(t, err, rpc.ErrorLimitExceeded)
}

func TestWorkspaceUploadExpiresAfterFiveIdleMinutes(t *testing.T) {
	r := newRig(t, "")
	s, w := inspectedWorkspaceWindow(t, r)
	workspaceID := w.open(startWorkspaceThread(t, r, r.cwd), "read", "write").WorkspaceID
	var begun workspaceUploadBegun
	w.must("dalgona/workspace/write", map[string]any{
		"stage": "begin", "workspaceId": workspaceID, "path": "a.txt", "expectedRevision": runner.WorkspaceAbsent,
		"total": "67108864", "digest": abcdDigest, "operationId": rpc.NewOperationID(),
	}, &begun)
	expires, err := time.Parse(time.RFC3339Nano, begun.ExpiresAt)
	if lease := time.Until(expires); err != nil || lease > 5*time.Minute || lease < 4*time.Minute {
		t.Fatalf("begin reports expiry %q (%v), want five minutes from now", begun.ExpiresAt, err)
	}
	large := &uploadProbe{t: t, w: w, id: begun.UploadID}
	small, err := beginUpload(w, workspaceID, "b.txt", "4", abcdDigest)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}

	ageUpload(t, s, small.id, 4*time.Minute)
	small.accept("0", "ab", "2")
	if lease := uploadLease(t, s, small.id); lease < 4*time.Minute+50*time.Second {
		t.Fatalf("a chunk left %v of the idle lease, want it renewed to five minutes", lease)
	}
	ageUpload(t, s, small.id, 5*time.Minute+time.Second)
	small.refuse("2", "cd", rpc.ErrorExpired)
	_, err = small.commit()
	refusedWith(t, err, rpc.ErrorExpired)

	if _, fillErr := beginUpload(w, workspaceID, "c.txt", "67108864", abcdDigest); fillErr != nil {
		t.Fatalf("begin that stages exactly 128 MiB: %v", fillErr)
	}
	_, err = beginUpload(w, workspaceID, "d.txt", "1", abcdDigest)
	refusedWith(t, err, rpc.ErrorLimitExceeded)
	ageUpload(t, s, large.id, 5*time.Minute+time.Second)
	if _, freedErr := beginUpload(w, workspaceID, "d.txt", "67108864", abcdDigest); freedErr != nil {
		t.Fatalf("begin of 64 MiB after the idle 64 MiB upload expired: %v", freedErr)
	}
	large.refuse("0", "abcd", rpc.ErrorExpired)
}

func stagedUpload(t *testing.T, s *server, id string, use func(*workspaceUpload)) {
	t.Helper()
	s.workspace.mu.Lock()
	defer s.workspace.mu.Unlock()
	upload := s.workspace.uploads[id]
	if upload == nil {
		t.Fatalf("upload %s is not staged", id)
	}
	use(upload)
}

func ageUpload(t *testing.T, s *server, id string, idle time.Duration) {
	t.Helper()
	stagedUpload(t, s, id, func(upload *workspaceUpload) { upload.expires = time.Now().Add(5*time.Minute - idle) })
}

func uploadLease(t *testing.T, s *server, id string) time.Duration {
	t.Helper()
	var lease time.Duration
	stagedUpload(t, s, id, func(upload *workspaceUpload) { lease = time.Until(upload.expires) })
	return lease
}
