//go:build gui

package transcript

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
)

func TestGeometryKeyCarriesTheDigestOfTheBundledFaces(t *testing.T) {
	sums, err := os.ReadFile(filepath.Join("..", "platform", "fontfaces", "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(sums)
	d, err := document.New(document.Header{Identity: document.Identity{Endpoint: "local", Thread: "t1", Turn: "u1", Item: "a1"}, Format: document.FormatMarkdown}, "plain text\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := geometryKey(d, 0, 0).Fonts, hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("geometry key font digest = %q, want the SHA-256 of fontfaces/SHA256SUMS %q", got, want)
	}
}
