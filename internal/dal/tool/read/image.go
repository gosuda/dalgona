package read

import (
	"bytes"
	encbin "encoding/binary"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

const (
	maxImageBytes     = 5 << 20
	maxImageDimension = 8192
)

type ImageMetadata struct {
	MIME   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func detectImageMIME(data []byte) string {
	switch {
	case isPNGMagic(data):
		return "image/png"
	case isJPEGMagic(data):
		return "image/jpeg"
	case isWebPMagic(data):
		return "image/webp"
	default:
		return ""
	}
}

func isPNGMagic(data []byte) bool {
	return len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
}

func isJPEGMagic(data []byte) bool {
	return len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff
}

func isWebPMagic(data []byte) bool {
	return len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP"))
}

func InspectImage(data []byte) (ImageMetadata, bool, error) {
	mime := detectImageMIME(data)
	if mime == "" {
		return ImageMetadata{}, false, nil
	}
	if len(data) > maxImageBytes {
		return ImageMetadata{}, true, fmt.Errorf("image exceeds %d-byte limit (%d bytes)", maxImageBytes, len(data))
	}
	width, height, err := imageDimensions(mime, data)
	if err != nil {
		return ImageMetadata{}, true, err
	}
	if width <= 0 || height <= 0 || width > maxImageDimension || height > maxImageDimension {
		return ImageMetadata{}, true, fmt.Errorf("image dimensions %dx%d exceed %dx%d bound", width, height, maxImageDimension, maxImageDimension)
	}
	return ImageMetadata{
		MIME:   mime,
		Width:  width,
		Height: height,
		Bytes:  len(data),
		SHA256: snapshot.Digest(data),
	}, true, nil
}

func renderImage(data []byte, display string) (tool.Result, bool, error) {
	meta, isImg, err := InspectImage(data)
	if !isImg {
		return tool.Result{}, false, nil
	}
	if err != nil {
		return tool.Result{}, true, fmt.Errorf("read: %s: %w", display, err)
	}
	rawMeta, err := json.Marshal(struct {
		Image ImageMetadata `json:"image"`
	}{Image: meta})
	if err != nil {
		return tool.Result{}, true, fmt.Errorf("read: encode image metadata: %w", err)
	}
	summary := fmt.Sprintf(
		"[image: %s mime=%s dimensions=%dx%d bytes=%d sha256=%s]\n",
		display, meta.MIME, meta.Width, meta.Height, meta.Bytes, meta.SHA256,
	)
	return tool.Result{Output: []byte(summary), OK: true, Path: display, Meta: jsontext.Value(rawMeta)}, true, nil
}

func imageDimensions(mime string, data []byte) (int, int, error) {
	switch mime {
	case "image/png":
		return pngDimensions(data)
	case "image/jpeg":
		return jpegDimensions(data)
	case "image/webp":
		return webpDimensions(data)
	default:
		return 0, 0, errors.New("unsupported image format")
	}
}

func pngDimensions(data []byte) (int, int, error) {
	if len(data) < 24 || !bytes.Equal(data[12:16], []byte("IHDR")) {
		return 0, 0, errors.New("malformed PNG header")
	}
	width := int(encbin.BigEndian.Uint32(data[16:20]))
	height := int(encbin.BigEndian.Uint32(data[20:24]))
	return width, height, nil
}

func jpegDimensions(data []byte) (int, int, error) {
	i := 2
	for i+4 <= len(data) {
		marker, next, err := nextJPEGMarker(data, i)
		if err != nil {
			return 0, 0, err
		}
		if marker == 0 || marker == 0xd9 || marker == 0xda {
			break
		}
		if isStandaloneJPEGMarker(marker) {
			i = next
			continue
		}
		segLen, err := readJPEGSegmentLen(data, next)
		if err != nil {
			return 0, 0, err
		}
		if isSOFMarker(marker) {
			return parseJPEGSOF(data, next, segLen)
		}
		i = next + segLen
	}
	return 0, 0, errors.New("JPEG missing SOF dimensions")
}

func nextJPEGMarker(data []byte, i int) (byte, int, error) {
	if data[i] != 0xff {
		return 0, 0, errors.New("malformed JPEG marker")
	}
	for i < len(data) && data[i] == 0xff {
		i++
	}
	if i >= len(data) {
		return 0, i, nil
	}
	return data[i], i + 1, nil
}

func readJPEGSegmentLen(data []byte, offset int) (int, error) {
	if offset+2 > len(data) {
		return 0, errors.New("truncated JPEG segment")
	}
	segLen := int(encbin.BigEndian.Uint16(data[offset : offset+2]))
	if segLen < 2 || offset+segLen > len(data) {
		return 0, errors.New("invalid JPEG segment length")
	}
	return segLen, nil
}

func parseJPEGSOF(data []byte, offset, segLen int) (int, int, error) {
	if segLen < 7 {
		return 0, 0, errors.New("truncated JPEG SOF segment")
	}
	height := int(encbin.BigEndian.Uint16(data[offset+3 : offset+5]))
	width := int(encbin.BigEndian.Uint16(data[offset+5 : offset+7]))
	return width, height, nil
}

func isStandaloneJPEGMarker(marker byte) bool {
	return marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8)
}

func isSOFMarker(marker byte) bool {
	switch marker {
	case 0xc0, 0xc1, 0xc2, 0xc3, 0xc5, 0xc6, 0xc7, 0xc9, 0xca, 0xcb, 0xcd, 0xce, 0xcf:
		return true
	default:
		return false
	}
}

func webpDimensions(data []byte) (int, int, error) {
	if len(data) < 20 {
		return 0, 0, errors.New("truncated WebP header")
	}
	switch string(data[12:16]) {
	case "VP8 ":
		return webpVP8Dimensions(data)
	case "VP8L":
		return webpVP8LDimensions(data)
	case "VP8X":
		return webpVP8XDimensions(data)
	default:
		return 0, 0, errors.New("unsupported WebP chunk")
	}
}

func webpVP8Dimensions(data []byte) (int, int, error) {
	if len(data) < 30 || data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
		return 0, 0, errors.New("malformed WebP VP8 frame")
	}
	width := int(encbin.LittleEndian.Uint16(data[26:28]) & 0x3fff)
	height := int(encbin.LittleEndian.Uint16(data[28:30]) & 0x3fff)
	return width, height, nil
}

func webpVP8LDimensions(data []byte) (int, int, error) {
	if len(data) < 25 || data[20] != 0x2f {
		return 0, 0, errors.New("malformed WebP VP8L frame")
	}
	bits := encbin.LittleEndian.Uint32(data[21:25])
	width := int(bits&0x3fff) + 1
	height := int((bits>>14)&0x3fff) + 1
	return width, height, nil
}

func webpVP8XDimensions(data []byte) (int, int, error) {
	if len(data) < 30 {
		return 0, 0, errors.New("malformed WebP VP8X header")
	}
	width := 1 + (int(data[24]) | int(data[25])<<8 | int(data[26])<<16)
	height := 1 + (int(data[27]) | int(data[28])<<8 | int(data[29])<<16)
	return width, height, nil
}
