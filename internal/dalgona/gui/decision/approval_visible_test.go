//go:build gui

package decision

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestApprovalCommandCannotHideOrImitateControls(t *testing.T) {
	var encoded, source strings.Builder
	for _, span := range [][2]rune{{0, 31}, {127, 159}, {0x61c, 0x61c}, {0x200b, 0x200f}, {0x2028, 0x202e}, {0x2060, 0x2069}, {0xfeff, 0xfeff}} {
		for r := span[0]; r <= span[1]; r++ {
			fmt.Fprintf(&encoded, `\u%04x`, r)
			source.WriteRune(r)
		}
	}
	const prefix = "שלום<U+202E><U+003C>"
	h := hostileApproval(t, prefix+encoded.String())
	escape := regexp.MustCompile(`<U\+[0-9A-F]{4,6}>`)
	unsafe := regexp.MustCompile(`[\x00-\x08\x0B-\x1F\x7F-\x9F\p{Cf}\x{2028}\x{2029}]`)
	for _, label := range h.labels() {
		if !strings.HasPrefix(label, "echo ") {
			continue
		}
		restored := escape.ReplaceAllStringFunc(label, func(token string) string {
			cp, err := strconv.ParseInt(token[3:len(token)-1], 16, 32)
			if err != nil {
				t.Fatal(err)
			}
			return string(rune(cp))
		})
		if !strings.Contains(label, "\t\n") || unsafe.MatchString(label) || restored != "echo "+prefix+source.String()+"tail" {
			t.Fatalf("hidden or ambiguous command %q", label)
		}
		return
	}
	t.Fatal("command missing")
}
