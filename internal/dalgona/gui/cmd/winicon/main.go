package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image/png"
	"io"
	"math"
	"os"

	"github.com/gosuda/dalgona/assets/brand"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
)

const (
	smallMarkBelow = 24
	largestSide    = 256
	icoHeaderSize  = 6
	icoEntrySize   = 16
	icoBitCount    = 32
	maxICOBytes    = 1 << 30
)

var iconSides = []int{16, 20, 24, 32, 40, 48, 64, 256}

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("winicon", flag.ContinueOnError)
	flags.SetOutput(stderr)
	out := flags.String("out", "", "ICO file to write")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *out == "" || flags.NArg() > 0 {
		fmt.Fprintln(stderr, "winicon: usage: winicon -out <file.ico>")
		return 2
	}
	ico, err := encodeICO(iconSides)
	if err == nil {
		err = os.WriteFile(*out, ico, 0o600)
	}
	if err != nil {
		fmt.Fprintf(stderr, "winicon: %v\n", err)
		return 1
	}
	return 0
}

func markFor(side int) []byte {
	if side < smallMarkBelow {
		return brand.MarkSmall
	}
	return brand.Mark
}

func renderMark(side int) ([]byte, error) {
	list, err := figure.DecodeSVG(markFor(side), figure.DecodeOptions{})
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err = figure.WritePNG(&buf, list, nil, float32(side)/list.Width); err != nil {
		return nil, err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(buf.Bytes()))
	if err != nil {
		return nil, err
	}
	if cfg.Width != side || cfg.Height != side {
		return nil, fmt.Errorf("the mark renders at %dx%d pixels, not %dx%d", cfg.Width, cfg.Height, side, side)
	}
	return buf.Bytes(), nil
}

type icoImage struct {
	dim byte
	png []byte
}

func encodeICO(sides []int) ([]byte, error) {
	images := make([]icoImage, len(sides))
	for i, side := range sides {
		if side < 1 || side > largestSide {
			return nil, fmt.Errorf("an icon side of %d pixels is outside 1 to %d", side, largestSide)
		}
		data, err := renderMark(side)
		if err != nil {
			return nil, fmt.Errorf("%d pixels: %w", side, err)
		}
		images[i].png = data
		if side < largestSide {
			images[i].dim = byte(side)
		}
	}
	return packICO(images)
}

func packICO(images []icoImage) ([]byte, error) {
	count := len(images)
	if count > math.MaxUint16 {
		return nil, fmt.Errorf("an ICO file holds at most %d images, not %d", math.MaxUint16, count)
	}
	offset := icoHeaderSize + icoEntrySize*count
	out := make([]byte, 0, offset)
	out = binary.LittleEndian.AppendUint16(out, 0)
	out = binary.LittleEndian.AppendUint16(out, 1)
	out = binary.LittleEndian.AppendUint16(out, uint16(count))
	for _, img := range images {
		size := len(img.png)
		if size > maxICOBytes || offset < 0 || offset > maxICOBytes {
			return nil, fmt.Errorf("the ICO file passes %d bytes", maxICOBytes)
		}
		out = append(out, img.dim, img.dim, 0, 0)
		out = binary.LittleEndian.AppendUint16(out, 1)
		out = binary.LittleEndian.AppendUint16(out, icoBitCount)
		out = binary.LittleEndian.AppendUint32(out, uint32(size))
		out = binary.LittleEndian.AppendUint32(out, uint32(offset))
		offset += size
	}
	for _, img := range images {
		out = append(out, img.png...)
	}
	return out, nil
}
