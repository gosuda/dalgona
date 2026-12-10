package figure

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
)

const minimalWebPBase64 = "UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA=="

func minimalWebPBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(minimalWebPBase64)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWebPInspectDecodeAndConvertToPNG(t *testing.T) {
	if ImageWebP.String() != "webp" || ImageWebP.MediaType() != "image/webp" {
		t.Fatalf("ImageWebP names = %q %q", ImageWebP.String(), ImageWebP.MediaType())
	}
	raw := minimalWebPBytes(t)
	checkWebPInspectAndDecode(t, raw)
	checkWebPConvertToPNG(t, raw)
}

func checkWebPInspectAndDecode(t *testing.T, raw []byte) {
	t.Helper()
	header, err := InspectImage(raw)
	if err != nil {
		t.Fatalf("InspectImage(webp): %v", err)
	}
	if header.Format != ImageWebP || header.Width != 1 || header.Height != 1 || header.PixelBytes != 4 {
		t.Fatalf("header = %+v, want 1x1 webp", header)
	}
	decoded, _, err := DecodeImage(raw)
	if err != nil || decoded.Rect.Dx() != 1 || decoded.Rect.Dy() != 1 {
		t.Fatalf("DecodeImage(webp) = %v, %v", decoded, err)
	}
}

func checkWebPConvertToPNG(t *testing.T, raw []byte) {
	t.Helper()
	pngBytes, pngHeader, err := ConvertWebPToPNG(raw)
	if err != nil {
		t.Fatalf("ConvertWebPToPNG: %v", err)
	}
	if pngHeader.Format != ImagePNG || pngHeader.Width != 1 || pngHeader.Height != 1 || len(pngBytes) == 0 {
		t.Fatalf("converted PNG header = %+v len=%d", pngHeader, len(pngBytes))
	}
}

func TestWebPRefusesTruncatedAndOversizedHeaders(t *testing.T) {
	raw := minimalWebPBytes(t)
	if _, err := InspectImage(raw[:14]); err == nil {
		t.Fatal("truncated WebP accepted")
	}
	oversized := make([]byte, 30)
	copy(oversized[0:4], "RIFF")
	binary.LittleEndian.PutUint32(oversized[4:8], 22)
	copy(oversized[8:12], "WEBP")
	copy(oversized[12:16], "VP8X")
	binary.LittleEndian.PutUint32(oversized[16:20], 10)
	oversized[24] = 0xFF
	oversized[25] = 0x4F
	oversized[26] = 0x00
	oversized[27] = 0x01
	if _, err := InspectImage(oversized); err == nil {
		t.Fatal("oversized VP8X WebP accepted")
	}
}
