package rpcserver

import (
	"io"
	"os"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestFsReadFileBoundsTheReadNotOnlyTheStatSize(t *testing.T) {
	const path = "/proc/kallsyms"
	file, err := os.Open(path)
	if err != nil {
		t.Skipf("open %s: %v", path, err)
	}
	info, statErr := file.Stat()
	length, readErr := io.Copy(io.Discard, file)
	_ = file.Close()
	if statErr != nil || readErr != nil || !info.Mode().IsRegular() || info.Size() != 0 || length <= 16<<20 {
		t.Skipf("%s is not a regular file that reports size 0 and holds more than 16 MiB: size %d, %d bytes, %v %v", path, info.Size(), length, statErr, readErr)
	}
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	c.fails("fs/readFile", map[string]any{"path": path}, rpc.CodeInvalidParams, "file larger than 16 MiB")
}
