package document

import (
	"errors"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

func TestPositionAndMarkdownRejectOffsetsOffScalarBoundaries(t *testing.T) {
	id := committed(t, "offsets")
	d, err := New(Header{Identity: id, Format: FormatMarkdown}, "a한b\n")
	if err != nil {
		t.Fatal(err)
	}
	start := Position{Document: id, Offset: 0, Affinity: After}
	rejected := []struct {
		name     string
		offset   int
		affinity Affinity
	}{
		{"second byte of a scalar", 2, After},
		{"third byte of a scalar", 3, Before},
		{"negative offset", -1, After},
		{"offset past the end", 7, Before},
		{"zero affinity", 0, 0},
		{"unknown affinity", 4, 3},
	}
	for _, c := range rejected {
		checkOffsetRejected(t, d, c.name, start, Position{Document: id, Offset: c.offset, Affinity: c.affinity})
	}
	for _, offset := range []int{0, 1, 4, 5, 6} {
		for _, affinity := range []Affinity{Before, After} {
			if _, err := d.Position(offset, affinity); err != nil {
				t.Errorf("Position(%d, %d) on a scalar boundary failed: %v", offset, affinity, err)
			}
		}
	}
	from := Position{Document: id, Offset: 1, Affinity: After}
	to := Position{Document: id, Offset: 4, Affinity: Before}
	if text, err := d.Markdown(from, to); err != nil || text != "한" {
		t.Errorf("Markdown(1, 4) = %q, %v, want the whole scalar", text, err)
	}
}

func checkOffsetRejected(t *testing.T, d *Document, name string, start, bad Position) {
	t.Helper()
	if _, err := d.Position(bad.Offset, bad.Affinity); !errors.Is(err, textinput.InvalidOffset) {
		t.Errorf("%s: Position(%d, %d) error %v, want InvalidOffset", name, bad.Offset, bad.Affinity, err)
	}
	if text, err := d.Markdown(bad, start); !errors.Is(err, textinput.InvalidOffset) {
		t.Errorf("%s: Markdown from the offset returned %q, error %v, want InvalidOffset", name, text, err)
	}
	if text, err := d.Markdown(start, bad); !errors.Is(err, textinput.InvalidOffset) {
		t.Errorf("%s: Markdown to the offset returned %q, error %v, want InvalidOffset", name, text, err)
	}
}
