package driftgate

import (
	"slices"
	"strings"
	"testing"
)

func TestLanguageDrift(t *testing.T) {
	design, err := readRepoFile(repoRoot(t), designDocRel)
	if err != nil {
		t.Fatal(err)
	}
	web := RenderWebLanguage()
	missing := slices.DeleteFunc(strings.Split(design, "\n"), func(line string) bool {
		return strings.HasPrefix(line, "|Timed out|")
	})
	for _, tc := range []struct{ name, design, web, file string }{
		{"missing", strings.Join(missing, "\n"), web, designDocRel},
		{"extra", strings.Replace(design, "|Offline|", "|Invented|Unknown.|\n|Offline|", 1), web, designDocRel},
		{"duplicate", strings.Replace(design, "|Offline|", "|Offline|Disconnected.|\n|Offline|", 1), web, designDocRel},
		{"stale web copy", design, strings.Replace(web, `"Waiting"`, `"Ready"`, 1), WebLanguage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFixture(t, root, map[string]string{designDocRel: tc.design, WebLanguage: tc.web})
			got := checkUILanguage(root)
			if len(got) != 1 || got[0].Check != languageCheck || got[0].File != tc.file {
				t.Fatalf("want one language finding in %s, got %v", tc.file, got)
			}
		})
	}
}
