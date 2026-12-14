package runner

import (
	"bytes"
	"testing"
)

func TestRemoteHandleIgnoresConflictingRequestIdentity(t *testing.T) {
	_, remote := remoteWorkspacePair(t)
	root, other := t.TempDir(), t.TempDir()
	writeWorkspaceFile(t, root, "data", "pinned")
	writeWorkspaceFile(t, other, "data", "other")
	handle := remoteWorkspaceSession(t, remote, root)
	req := WorkspaceRequest{Op: WorkspaceRead, Root: other, Path: "data"}
	control, err := remote.Workspace(t.Context(), req)
	if err != nil || string(control.Data) != "other" {
		t.Fatalf("unbound read = %q, %v", control.Data, err)
	}
	req.Token = "invalid"
	got, err := handle.Workspace(t.Context(), req)
	if err != nil || string(got.Data) != "pinned" {
		t.Fatalf("conflicting token displaced pin: %q, %v", got.Data, err)
	}
}

func TestRemoteReadCapsBinaryPageWithoutLosingOffset(t *testing.T) {
	_, remote := remoteWorkspacePair(t)
	root := t.TempDir()
	const mib = 1 << 20
	payload := bytes.Repeat([]byte{0, 255, 128, 1}, mib/4+1)
	writeWorkspaceFile(t, root, "data", string(payload))
	for _, tc := range []struct{ limit, want int64 }{{mib - 1, mib - 1}, {mib, mib}, {mib + 1, mib}} {
		got, err := remote.Workspace(t.Context(), WorkspaceRequest{
			Op: WorkspaceRead, Root: root, Path: "data", Offset: 1, Limit: tc.limit,
		})
		if err != nil || !bytes.Equal(got.Data, payload[1:1+tc.want]) {
			t.Fatalf("limit %d: got %d bytes, %v, want %d bytes from offset 1", tc.limit, len(got.Data), err, tc.want)
		}
	}
}
