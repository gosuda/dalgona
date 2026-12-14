package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	imageLimit        = 5 << 20
	imageRequestLimit = 10 << 20
	imageCountLimit   = 10
	clipboardTimeout  = 5 * time.Second
)

type imageMsg struct {
	text          string
	at            int
	mime, data    string
	width, height int
	err           error
}

func imageError(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

func imagePath(text string) (string, bool) {
	if strings.Contains(text, "\n") {
		return "", false
	}
	path := unquotePaste(text)
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return path, true
	}
	return "", false
}

func unquotePaste(text string) string {
	path := text
	if n := len(path); n >= 2 && (path[0] == '\'' || path[0] == '"') && path[n-1] == path[0] {
		path = path[1 : n-1]
	}
	return strings.TrimPrefix(path, "file://")
}

func unescapePaste(path string) string {
	var out strings.Builder
	for i := 0; i < len(path); i++ {
		if path[i] == '\\' && i+1 < len(path) && strings.IndexByte(" '\"()", path[i+1]) >= 0 {
			i++
		}
		out.WriteByte(path[i])
	}
	return out.String()
}

func resolvePaste(raw string) string {
	if _, err := os.Stat(raw); err == nil {
		return raw
	}
	return unescapePaste(raw)
}

func pastedImage(text string, at int, raw string) tea.Cmd {
	return func() tea.Msg {
		path := resolvePaste(raw)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		name := filepath.Base(path)
		if info.Size() > imageLimit {
			return imageMsg{text: text, err: imageError("Image %s is %d bytes, over the 5 MiB limit", name, info.Size())}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return imageMsg{text: text, err: imageError("cannot read image %s: %v; check the path and permissions", name, err)}
		}
		msg := decodeImage(name, data)
		msg.text, msg.at = text, at
		return msg
	}
}

const windowsClipboardScript = "$i = Get-Clipboard -Format Image; if ($i) { $m = New-Object IO.MemoryStream; $i.Save($m, [Drawing.Imaging.ImageFormat]::Png); [Convert]::ToBase64String($m.ToArray()) }"

func decodeImage(name string, data []byte) imageMsg {
	if len(data) > imageLimit {
		return imageMsg{err: imageError("Image %s is %d bytes, over the 5 MiB limit", name, len(data))}
	}
	mime := detectImageContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/gif":
		config, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return imageMsg{err: imageError("cannot read image %s: %v; check the path and permissions", name, err)}
		}
		return imageMsg{mime: mime, data: base64.StdEncoding.EncodeToString(data), width: config.Width, height: config.Height}
	case "image/webp":
		w, h, err := decodeWebPDimensions(data)
		if err != nil {
			return imageMsg{err: imageError("cannot read image %s: %v; check the path and permissions", name, err)}
		}
		return imageMsg{mime: mime, data: base64.StdEncoding.EncodeToString(data), width: w, height: h}
	default:
		return imageMsg{err: imageError("unsupported image type %s; send PNG, JPEG, GIF or WebP", mime)}
	}
}

func detectImageContentType(data []byte) string {
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	return http.DetectContentType(data)
}

func decodeWebPDimensions(data []byte) (int, int, error) {
	if len(data) < 20 {
		return 0, 0, errors.New("truncated WebP header")
	}
	switch string(data[12:16]) {
	case "VP8 ":
		return decodeWebPVP8(data)
	case "VP8L":
		return decodeWebPVP8L(data)
	case "VP8X":
		return decodeWebPVP8X(data)
	default:
		return 0, 0, errors.New("unsupported WebP chunk")
	}
}

func decodeWebPVP8(data []byte) (int, int, error) {
	if len(data) < 30 || data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
		return 0, 0, errors.New("malformed WebP VP8 frame")
	}
	return int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff), int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff), nil
}

func decodeWebPVP8L(data []byte) (int, int, error) {
	if len(data) < 25 || data[20] != 0x2f {
		return 0, 0, errors.New("malformed WebP VP8L frame")
	}
	bits := binary.LittleEndian.Uint32(data[21:25])
	return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, nil
}

func decodeWebPVP8X(data []byte) (int, int, error) {
	if len(data) < 30 {
		return 0, 0, errors.New("malformed WebP VP8X header")
	}
	w := 1 + (int(data[24]) | int(data[25])<<8 | int(data[26])<<16)
	h := 1 + (int(data[27]) | int(data[28])<<8 | int(data[29])<<16)
	return w, h, nil
}

func decodedBytes(encoded string) int {
	padding := len(encoded) - len(strings.TrimRight(encoded, "="))
	return base64.StdEncoding.DecodedLen(len(encoded)) - padding
}

func clipboardTool(goos string, getenv func(string) string, lookPath func(string) (string, error)) ([]string, bool) {
	switch goos {
	case "darwin":
		_, err := lookPath("pngpaste")
		return []string{"pngpaste", "-"}, err == nil
	case "windows":
		return []string{"powershell", "-NoProfile", "-Command", windowsClipboardScript}, true
	}
	if argv, ok := linuxDisplayClipboard(getenv, lookPath); ok {
		return argv, true
	}
	if getenv("WSL_DISTRO_NAME") != "" || getenv("WSL_INTEROP") != "" {
		if _, err := lookPath("powershell.exe"); err == nil {
			return []string{"powershell.exe", "-NoProfile", "-Command", windowsClipboardScript}, true
		}
	}
	return nil, false
}

func linuxDisplayClipboard(getenv func(string) string, lookPath func(string) (string, error)) ([]string, bool) {
	if getenv("WAYLAND_DISPLAY") != "" {
		if _, err := lookPath("wl-paste"); err == nil {
			return []string{"wl-paste", "--type", "image/png"}, true
		}
	}
	if getenv("DISPLAY") != "" {
		if _, err := lookPath("xclip"); err == nil {
			return []string{"xclip", "-selection", "clipboard", "-t", "image/png", "-o"}, true
		}
	}
	return nil, false
}

func isBase64ClipboardTool(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	name := strings.ToLower(filepath.Base(argv[0]))
	return name == "powershell" || name == "powershell.exe"
}

func clipboardBinary(argv []string) tea.Cmd {
	return clipboardRead(argv, func(out []byte) ([]byte, error) { return out, nil })
}

func clipboardBase64(argv []string) tea.Cmd {
	return clipboardRead(argv, func(out []byte) ([]byte, error) {
		return base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	})
}

func clipboardRead(argv []string, decode func([]byte) ([]byte, error)) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), clipboardTimeout)
		defer cancel()
		out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
		if err != nil {
			return imageMsg{err: imageError("cannot read image clipboard: %v; paste the image path instead", err)}
		}
		data, err := decode(out)
		if err != nil {
			return imageMsg{err: imageError("cannot read image clipboard: %v; paste the image path instead", err)}
		}
		if len(data) == 0 {
			return imageMsg{err: imageError("the clipboard holds no image; copy an image or paste its path")}
		}
		return decodeImage("clipboard", data)
	}
}
