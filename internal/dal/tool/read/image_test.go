package read

import (
	"bytes"
	encbin "encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makePNGHeader(w, h uint32) []byte {
	buf := make([]byte, 24)
	copy(buf[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	encbin.BigEndian.PutUint32(buf[8:12], 13)
	copy(buf[12:16], []byte("IHDR"))
	encbin.BigEndian.PutUint32(buf[16:20], w)
	encbin.BigEndian.PutUint32(buf[20:24], h)
	return buf
}

func makeJPEGHeader(w, h uint16) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0xff, 0xd8, 0xff, 0xc0})
	_ = encbin.Write(&buf, encbin.BigEndian, uint16(11))
	buf.WriteByte(8)
	_ = encbin.Write(&buf, encbin.BigEndian, h)
	_ = encbin.Write(&buf, encbin.BigEndian, w)
	buf.Write([]byte{1, 1, 0x11, 0, 0xff, 0xd9})
	return buf.Bytes()
}

func makeWebPVP8X(w, h uint32) []byte {
	buf := make([]byte, 30)
	copy(buf[0:4], []byte("RIFF"))
	encbin.LittleEndian.PutUint32(buf[4:8], 22)
	copy(buf[8:12], []byte("WEBP"))
	copy(buf[12:16], []byte("VP8X"))
	encbin.LittleEndian.PutUint32(buf[16:20], 10)
	wm := w - 1
	hm := h - 1
	buf[24], buf[25], buf[26] = byte(wm&0xff), byte((wm>>8)&0xff), byte((wm>>16)&0xff)
	buf[27], buf[28], buf[29] = byte(hm&0xff), byte((hm>>8)&0xff), byte((hm>>16)&0xff)
	return buf
}

func TestReadImageValidationPNGJPEGWebP(t *testing.T) {
	env, cwd := readTestEnv(t)
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"a.png", makePNGHeader(640, 480), "mime=image/png dimensions=640x480"},
		{"b.jpg", makeJPEGHeader(1024, 768), "mime=image/jpeg dimensions=1024x768"},
		{"c.webp", makeWebPVP8X(1920, 1080), "mime=image/webp dimensions=1920x1080"},
		{"d.webp", makeWebPVP8X(512, 512), "mime=image/webp dimensions=512x512"},
	}
	for _, tc := range cases {
		if err := os.WriteFile(filepath.Join(cwd, tc.name), tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		res := mustRead(t, env, `{"path":"`+tc.name+`"}`)
		if !res.OK || !strings.Contains(string(res.Output), tc.want) {
			t.Fatalf("%s output = %q, want %q", tc.name, res.Output, tc.want)
		}
		if !strings.Contains(string(res.Meta), `"image":{`) {
			t.Fatalf("%s meta = %s, want image metadata", tc.name, res.Meta)
		}
	}
}

func TestReadImageRejectsOversizedAndMalformed(t *testing.T) {
	env, cwd := readTestEnv(t)
	if err := os.WriteFile(filepath.Join(cwd, "huge.png"), makePNGHeader(9000, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callRead(t, env, `{"path":"huge.png"}`); err == nil || !strings.Contains(err.Error(), "exceed") {
		t.Fatalf("huge.png err = %v, want dimension bound error", err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "bad.webp"), []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callRead(t, env, `{"path":"bad.webp"}`); err == nil {
		t.Fatal("malformed webp accepted")
	}
	if err := os.WriteFile(filepath.Join(cwd, "bad-ascii.webp"), []byte("RIFF1234WEBPVP8X1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callRead(t, env, `{"path":"bad-ascii.webp"}`); err == nil || !strings.Contains(err.Error(), "WebP") {
		t.Fatalf("bad-ascii.webp err = %v, want WebP error instead of text output", err)
	}
}
