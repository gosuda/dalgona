package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/assets/brand"
)

type icoEntry struct {
	side   int
	planes uint16
	bits   uint16
	data   []byte
}

func readICO(t *testing.T, ico []byte) []icoEntry {
	t.Helper()
	if len(ico) < icoHeaderSize || binary.LittleEndian.Uint16(ico) != 0 || binary.LittleEndian.Uint16(ico[2:]) != 1 {
		t.Fatalf("ICO header % x, want reserved 0 and type 1", ico[:min(len(ico), icoHeaderSize)])
	}
	entries := make([]icoEntry, binary.LittleEndian.Uint16(ico[4:]))
	for i := range entries {
		entries[i] = readEntry(t, ico, i)
	}
	return entries
}

func readEntry(t *testing.T, ico []byte, i int) icoEntry {
	t.Helper()
	e := ico[icoHeaderSize+i*icoEntrySize:]
	if e[1] != e[0] || e[2] != 0 || e[3] != 0 {
		t.Fatalf("entry %d: width %d, height %d, colours %d, reserved %d", i, e[0], e[1], e[2], e[3])
	}
	side := int(e[0])
	if side == 0 {
		side = largestSide
	}
	size, offset := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
	if uint64(offset)+uint64(size) > uint64(len(ico)) {
		t.Fatalf("entry %d: %d bytes at %d pass the end of a %d-byte file", i, size, offset, len(ico))
	}
	return icoEntry{side: side, planes: binary.LittleEndian.Uint16(e[4:]), bits: binary.LittleEndian.Uint16(e[6:]), data: ico[offset : offset+size]}
}

func decodeEntry(t *testing.T, e icoEntry) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(e.data))
	if err != nil {
		t.Fatalf("%d px entry is not a PNG: %v", e.side, err)
	}
	if b := img.Bounds(); b.Dx() != e.side || b.Dy() != e.side {
		t.Fatalf("%d px entry holds a %v image", e.side, b)
	}
	return img
}

func TestEncodeICOHoldsEachSideAsPNG(t *testing.T) {
	t.Parallel()
	ico, err := encodeICO(iconSides)
	if err != nil {
		t.Fatal(err)
	}
	entries := readICO(t, ico)
	if len(entries) != len(iconSides) {
		t.Fatalf("%d entries, want %d", len(entries), len(iconSides))
	}
	for i, e := range entries {
		if e.side != iconSides[i] || e.planes != 1 || e.bits != icoBitCount {
			t.Fatalf("entry %d: side %d, planes %d, bits %d; want side %d, planes 1, bits %d", i, e.side, e.planes, e.bits, iconSides[i], icoBitCount)
		}
		decodeEntry(t, e)
	}
}

func TestLargestEntryShowsTheCandyFaceOnAClearGround(t *testing.T) {
	t.Parallel()
	ico, err := encodeICO([]int{largestSide})
	if err != nil {
		t.Fatal(err)
	}
	img := decodeEntry(t, readICO(t, ico)[0])
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatalf("corner alpha %d, want a transparent corner", a)
	}
	face := color.NRGBAModel.Convert(img.At(largestSide/2, largestSide*59/120)).(color.NRGBA)
	if face != (color.NRGBA{R: 0xDA, G: 0x70, B: 0x2C, A: 0xFF}) {
		t.Fatalf("face pixel %v, want opaque #DA702C", face)
	}
}

func TestSidesBelowTwentyFourUseTheSmallMark(t *testing.T) {
	t.Parallel()
	for _, side := range iconSides {
		want := brand.Mark
		if side < 24 {
			want = brand.MarkSmall
		}
		if !bytes.Equal(markFor(side), want) {
			t.Errorf("%d px uses the wrong mark", side)
		}
	}
}

func TestEncodeICORefusesASideOutsideTheFormat(t *testing.T) {
	t.Parallel()
	for _, side := range []int{0, largestSide + 1} {
		if _, err := encodeICO([]int{side}); err == nil {
			t.Errorf("side %d: no error", side)
		}
	}
}

func TestRunWritesTheIconFile(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "dalgona.ico")
	var stderr bytes.Buffer
	if code := run([]string{"-out", out}, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	ico, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(readICO(t, ico)); got != len(iconSides) {
		t.Fatalf("%d entries, want %d", got, len(iconSides))
	}
}

func TestRunRefusesAMissingOutput(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	if code := run(nil, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage") {
		t.Fatalf("exit %d, stderr %q; want exit 2 and the usage line", code, stderr.String())
	}
}
