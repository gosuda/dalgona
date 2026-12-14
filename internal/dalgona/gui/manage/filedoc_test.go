//go:build gui

package manage

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func openStored(t *testing.T, data string) (*rig, *Files, *workspaceServer) {
	t.Helper()
	r, p, server := filesRig(t)
	server.replace("a.txt", "r1", data)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	return r, p, server
}

func mustLackEditor(t *testing.T, r *rig, p *Files) {
	t.Helper()
	for _, label := range []string{"File text", "Save", "Save as", "Find in file"} {
		if _, ok := r.find(label); ok {
			t.Fatalf("a file that is not editable text shows %q among %s", label, r.labels())
		}
	}
	if got := p.doc.text.text(); got != "" || p.doc.dirty() {
		t.Fatalf("the editor buffer holds %q (dirty=%v) for a file that is not editable text", got, p.doc.dirty())
	}
}

func TestFilesShowOnePointedActionWhileAPromptOffersItsOwn(t *testing.T) {
	r, p, server := filesRig(t)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "mine\n")
	if got := p.saveVariant(); got != pointed {
		t.Fatalf("Save of a dirty file with no prompt has variant %d, want the pointed fill", got)
	}
	r.click(p, "File c.txt")
	r.mustShow("a.txt has unsaved changes.")
	r.button("Save changes")
	if got := p.saveVariant(); got != secondary {
		t.Fatalf("Save beside the pointed Save changes prompt has variant %d, want secondary", got)
	}
	r.click(p, "Keep editing")
	r.settle(p, &p.work)
	server.replace("a.txt", "r2", "theirs")
	r.click(p, "Save")
	r.settle(p, &p.work)
	r.mustShow("The file changed since you loaded it. Choose which version to keep")
	r.button("Keep my version")
	if got := p.saveVariant(); got != secondary {
		t.Fatalf("Save beside the pointed Keep my version prompt has variant %d, want secondary", got)
	}
}

func TestFilesShowABinaryFileAsMetadataWithoutAnEditor(t *testing.T) {
	r, p, _ := openStored(t, "ab\x00cd")
	r.mustShow("Binary file; it is not shown as text.")
	r.mustShow("revision r1")
	r.button("Export file")
	mustLackEditor(t, r, p)
}

func TestFilesKeepInvalidUTF8BytesOutOfTheEditorAndExportThemExactly(t *testing.T) {
	const stored = "caf\xe9 au lait"
	r, p, server := openStored(t, stored)
	r.mustShow("This file is not valid UTF-8, so editing is unavailable")
	mustLackEditor(t, r, p)
	loads := len(r.daemon.sent(rpc.MethodWorkspaceRead))
	r.chosen = filepath.Join(t.TempDir(), "exported")
	r.click(p, "Export file")
	r.settle(p, &p.work)
	r.mustShow("Exported a.txt from builder.")
	got, err := os.ReadFile(r.chosen)
	if err != nil || string(got) != stored {
		t.Fatalf("exported bytes %q (%v), want the stored bytes %q", got, err, stored)
	}
	reads := r.daemon.sent(rpc.MethodWorkspaceRead)[loads:]
	if len(reads) != 3 {
		t.Fatalf("exporting 12 bytes in 4-byte chunks took %d reads, want 3", len(reads))
	}
	for i, c := range reads {
		want := rpc.WorkspaceReadParams{WorkspaceID: "w-1", Path: "a.txt", Offset: []string{"0", "4", "8"}[i], Limit: chunkLimit}
		if i > 0 {
			want.ExpectedRevision = "r1"
		}
		if got := params[rpc.WorkspaceReadParams](t, c); got != want {
			t.Fatalf("export read %d = %+v, want %+v", i, got, want)
		}
	}
	if server.content("a.txt") != stored || len(r.daemon.sent(rpc.MethodWorkspaceWrite)) != 0 {
		t.Fatal("opening and exporting an undecodable file wrote to the workspace")
	}
}

func TestFilesStopLoadingAFileLargerThanTheEditorLimit(t *testing.T) {
	r, p, _ := openStored(t, strings.Repeat("a", 3<<19))
	r.mustShow("This file is 1.5 MiB; the viewer loads at most 1.0 MiB. Export it to open it elsewhere.")
	mustLackEditor(t, r, p)
	if n := len(r.daemon.sent(rpc.MethodWorkspaceRead)); n != 1 {
		t.Fatalf("a 1.5 MiB file took %d reads, want 1: loading stops at the declared total", n)
	}
	if len(p.doc.loaded.Data) != 0 {
		t.Fatalf("the viewer kept %d bytes of a file over its limit", len(p.doc.loaded.Data))
	}
}

func checkExportRefused(t *testing.T, r *rig, p *Files, wantReads int) {
	t.Helper()
	loads := len(r.daemon.sent(rpc.MethodWorkspaceRead))
	r.chosen = filepath.Join(t.TempDir(), "exported")
	r.click(p, "Export file")
	r.settle(p, &p.work)
	r.mustShow("Export failed: the file exceeds the 64 MiB transfer limit")
	if n := len(r.daemon.sent(rpc.MethodWorkspaceRead)) - loads; n != wantReads {
		t.Fatalf("the refused export read %d chunks, want %d", n, wantReads)
	}
	if _, err := os.Stat(r.chosen); !os.IsNotExist(err) {
		t.Fatalf("the refused export touched its destination: %v", err)
	}
}

func TestFilesRefuseToExportMoreThanTheTransferLimit(t *testing.T) {
	oversize := string(bytes.Repeat([]byte{'a'}, 64<<20+1))
	t.Run("declared size", func(t *testing.T) {
		r, p, server := filesRig(t)
		server.replace("a.txt", "r1", oversize)
		r.click(p, "Refresh")
		r.settle(p, &p.work)
		r.click(p, "File a.txt")
		r.settle(p, &p.work)
		checkExportRefused(t, r, p, 0)
	})
	t.Run("size found while reading", func(t *testing.T) {
		r, p, _ := openStored(t, oversize)
		r.mustShow("11 bytes")
		checkExportRefused(t, r, p, 1)
	})
}
