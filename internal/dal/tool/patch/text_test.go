package patch

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestDecodeDocumentRejectsNULPastFirstKiB(t *testing.T) {
	raw := []byte(strings.Repeat("a", 9000) + "\x00\n")
	t.Run("hashline-light", func(t *testing.T) {
		env, cwd := editTestEnv(t)
		writeFixture(t, cwd, "f.txt", string(raw))
		ref := seedReference(env, "f.txt", string(raw), true)
		_, err := runPatch(t, env, HashlineLight, profileInput("f.txt", ref, "PUT 1:\n+x\n"))
		requireWrappedOutcome(t, err, HashlineLight, rejected(tool.ReasonInvalidShape, tool.ErrClassFile))
		got, readErr := os.ReadFile(filepath.Join(cwd, "f.txt"))
		if readErr != nil || !bytes.Equal(got, raw) {
			t.Fatalf("refused binary edit changed disk bytes: err=%v len=%d", readErr, len(got))
		}
	})
	t.Run("replace", func(t *testing.T) {
		env, cwd := editTestEnv(t)
		writeFixture(t, cwd, "f.txt", string(raw))
		_, err := runPatch(t, env, Replace, `{"changes":[{"path":"f.txt","old":"aaa","new":"bbb"}]}`)
		if err == nil {
			t.Fatal("replace accepted binary file with NUL past 8 KiB")
		}
		if got := outcomeOf(err); got.Reason != tool.ReasonInvalidShape || got.Class != tool.ErrClassFile {
			t.Fatalf("replace binary outcome = %+v, want invalid_shape/file", got)
		}
		got, readErr := os.ReadFile(filepath.Join(cwd, "f.txt"))
		if readErr != nil || !bytes.Equal(got, raw) {
			t.Fatalf("refused binary edit changed disk bytes: err=%v len=%d", readErr, len(got))
		}
	})
}
