//go:build linux || darwin

package runner

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const digestSettleWait = 2100 * time.Millisecond

func specFileRevision(t *testing.T, target, content string) string {
	t.Helper()
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	var fixed [24]byte
	binary.BigEndian.PutUint64(fixed[0:], uint64(info.Mode()))
	binary.BigEndian.PutUint64(fixed[8:], uint64(len(content)))
	binary.BigEndian.PutUint64(fixed[16:], uint64(info.ModTime().UnixNano())) //nolint:gosec // the time bits feed a digest
	identity := sha256.Sum256([]byte(content))
	digest := sha256.New()
	digest.Write(fixed[:])
	digest.Write(identity[:])
	return hex.EncodeToString(digest.Sum(nil))
}

func rewriteKeepingModTime(t *testing.T, target, content string) {
	t.Helper()
	before, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if writeErr := os.WriteFile(target, []byte(content), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	if chtimesErr := os.Chtimes(target, before.ModTime(), before.ModTime()); chtimesErr != nil {
		t.Fatal(chtimesErr)
	}
}

func TestSettledFileRevisionReadsContentOnce(t *testing.T) {
	t.Parallel()
	target := filepath.Join(t.TempDir(), "settled.txt")
	if err := os.WriteFile(target, []byte("settled\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(digestSettleWait)
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	content := func() (io.ReadCloser, error) {
		reads++
		return os.Open(target)
	}
	want := specFileRevision(t, target, "settled\n")
	for call := range 3 {
		if got := revisionOf(info, content); got != want {
			t.Fatalf("call %d: revision %s, want %s", call, got, want)
		}
	}
	if reads != 1 {
		t.Fatalf("an unchanged settled file was read %d times, want 1", reads)
	}
}

func TestSameSizeEditOfSettledFileChangesRevision(t *testing.T) {
	t.Parallel()
	local, root := workspaceLocal(t)
	target := filepath.Join(root, "a.txt")
	writeWorkspaceFile(t, root, "a.txt", "aaaa")
	time.Sleep(digestSettleWait)
	for call := range 2 {
		if got, want := workspaceRevision(t, local, root, "a.txt"), specFileRevision(t, target, "aaaa"); got != want {
			t.Fatalf("call %d: settled revision %s, want %s", call, got, want)
		}
	}
	rewriteKeepingModTime(t, target, "bbbb")
	want := specFileRevision(t, target, "bbbb")
	if got := workspaceRevision(t, local, root, "a.txt"); got != want {
		t.Fatalf("revision after a same-size edit with a restored modification time = %s, want %s", got, want)
	}
	time.Sleep(digestSettleWait)
	if got := workspaceRevision(t, local, root, "a.txt"); got != want {
		t.Fatalf("settled revision after a same-size edit = %s, want %s", got, want)
	}
	read, err := local.Workspace(context.Background(), WorkspaceRequest{Op: WorkspaceRead, Root: root, Path: "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if read.Revision != want || string(read.Data) != "bbbb" {
		t.Fatalf("read after the edit = %q at %s, want bbbb at %s", read.Data, read.Revision, want)
	}
}

func TestFreshFileRevisionReadsContentEachTime(t *testing.T) {
	target := filepath.Join(t.TempDir(), "fresh.txt")
	if err := os.WriteFile(target, []byte("aaaa"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"aaaa", "bbbb", "cccc"} {
		content := func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
		if got, want := revisionOf(info, content), specFileRevision(t, target, body); got != want {
			t.Fatalf("revision of a file changed under 2 s ago with content %q = %s, want %s", body, got, want)
		}
	}
}
