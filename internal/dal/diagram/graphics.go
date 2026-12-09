package diagram

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi/kitty"
)

const (
	maxKittyImageID = uint32((1 << 24) - 1)
	maxKittyRows    = 200
)

func EncodeKitty(pngData []byte, id uint32, cols, rows int) (string, []string, error) {
	if id < MinKittyImageID || id > maxKittyImageID {
		return "", nil, fmt.Errorf("kitty image id %d outside [%d, %d]", id, MinKittyImageID, maxKittyImageID)
	}
	if cols < 1 || rows < 1 || rows > maxKittyRows {
		return "", nil, fmt.Errorf("kitty image grid %dx%d out of bounds", cols, rows)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pngData))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return "", nil, errors.New("invalid PNG payload for kitty graphics")
	}
	upload := kittyAtomicUpload(pngData, kittyFrame{id: id, cols: cols, rows: rows, pxW: cfg.Width, pxH: cfg.Height})
	lines := kittyPlaceholders(id, cols, rows)
	return upload, lines, nil
}

type kittyFrame struct {
	id   uint32
	cols int
	rows int
	pxW  int
	pxH  int
}

func kittyAtomicUpload(pngData []byte, f kittyFrame) string {
	encoded := base64.StdEncoding.EncodeToString(pngData)
	head := fmt.Sprintf("\x1b_Ga=T,U=1,f=100,q=2,i=%d,c=%d,r=%d,s=%d,v=%d", f.id, f.cols, f.rows, f.pxW, f.pxH)
	if len(encoded) <= kitty.MaxChunkSize {
		return head + ";" + encoded + "\x1b\\"
	}
	var out strings.Builder
	out.Grow(len(encoded) + (len(encoded)/kitty.MaxChunkSize+1)*24 + len(head))
	for start := 0; start < len(encoded); {
		end := min(start+kitty.MaxChunkSize, len(encoded))
		more := "m=0;"
		if end < len(encoded) {
			more = "m=1;"
		}
		if start == 0 {
			out.WriteString(head)
			out.WriteByte(',')
		} else {
			out.WriteString("\x1b_G")
		}
		out.WriteString(more)
		out.WriteString(encoded[start:end])
		out.WriteString("\x1b\\")
		start = end
	}
	return out.String()
}

func kittyPlaceholders(id uint32, cols, rows int) []string {
	fg := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", (id>>16)&0xff, (id>>8)&0xff, id&0xff)
	col0 := string(kitty.Diacritic(0))
	tail := strings.Repeat(string(kitty.Placeholder), cols-1)
	lines := make([]string, rows)
	for r := range rows {
		var b strings.Builder
		b.WriteString(fg)
		b.WriteRune(kitty.Placeholder)
		b.WriteRune(kitty.Diacritic(r))
		b.WriteString(col0)
		b.WriteString(tail)
		b.WriteString("\x1b[39m")
		lines[r] = b.String()
	}
	return lines
}

func KittyDelete(id uint32) string {
	if id < MinKittyImageID {
		return ""
	}
	return "\x1b_Ga=d,d=i,i=" + strconv.FormatUint(uint64(id), 10) + ",q=2\x1b\\"
}

func KittyDeleteAll(ids []uint32) string {
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(KittyDelete(id))
	}
	return b.String()
}

func EncodeIterm(name string, pngData []byte, cols, rows int) ([]string, error) {
	if len(pngData) == 0 || cols < 1 || rows < 1 {
		return nil, errors.New("invalid PNG payload or dimensions for iTerm2 graphics")
	}
	if name == "" {
		name = "diagram.png"
	}
	seq := "\x1b]1337;File=name=" + base64.StdEncoding.EncodeToString([]byte(name)) +
		";size=" + strconv.Itoa(len(pngData)) +
		";inline=1;preserveAspectRatio=1;width=" + strconv.Itoa(cols) +
		";height=" + strconv.Itoa(rows) +
		":" + base64.StdEncoding.EncodeToString(pngData) + "\a"
	lines := make([]string, rows)
	lines[0] = seq
	return lines, nil
}
