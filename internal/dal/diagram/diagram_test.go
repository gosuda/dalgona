package diagram

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi/kitty"
)

const (
	testHangWorkerArg    = "--test-diagram-hang-worker"
	testRepliedWorkerArg = "--test-diagram-replied-worker"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case WorkerArgument:
			os.Exit(WorkerMain(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
		case testRepliedWorkerArg:
			if _, err := readFrame(os.Stdin); err != nil {
				os.Exit(1)
			}
			if err := writeFrame(os.Stdout, []byte(`{"boxArt":"done"}`)); err != nil {
				os.Exit(1)
			}
			if err := os.WriteFile(os.Args[2], []byte("sent"), 0o600); err != nil {
				os.Exit(1)
			}
			time.Sleep(4 * time.Second)
			os.Exit(0)
		case testHangWorkerArg:
			_, _ = readFrame(os.Stdin)
			time.Sleep(time.Hour)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func TestBoxArtFitsWithinMaxCols(t *testing.T) {
	t.Parallel()
	mermaidWide := "graph LR\n  AlphaNode[Long Alpha Service Name] --> BetaNode[Long Beta Service Name] --> GammaNode[Long Gamma Service Name]\n"
	art, err := renderMermaidBoxArt(mermaidWide, 60)
	if err != nil {
		t.Fatalf("mermaid box art at 60 cols: %v", err)
	}
	if w := MaxLineWidth(art); w > 60 {
		t.Fatalf("mermaid box art width = %d, want <= 60:\n%s", w, art)
	}
	if _, wideErr := renderMermaidBoxArt(mermaidWide, 6); !errors.Is(wideErr, ErrTooWide) {
		t.Fatalf("mermaid at 6 cols = %v, want ErrTooWide", wideErr)
	}

	d2Wide := "direction: right\na -> b -> c -> d -> e\n"
	compiled, err := compileD2(context.Background(), d2Wide)
	if err != nil {
		t.Fatalf("compile d2: %v", err)
	}
	fullArt, err := renderD2AtScale(context.Background(), compiled, 1.0)
	if err != nil {
		t.Fatalf("full-scale d2: %v", err)
	}
	fullW := MaxLineWidth(fullArt)
	targetCols := fullW - 6
	fitted, err := renderD2BoxArt(context.Background(), compiled, targetCols)
	if err != nil {
		t.Fatalf("fitted d2 at %d cols (full was %d): %v", targetCols, fullW, err)
	}
	if w := MaxLineWidth(fitted); w > targetCols {
		t.Fatalf("d2 box art width = %d, want <= %d:\n%s", w, targetCols, fitted)
	}
	if _, err := renderD2BoxArt(context.Background(), compiled, 4); !errors.Is(err, ErrTooWide) {
		t.Fatalf("d2 at 4 cols = %v, want ErrTooWide", err)
	}
}

func TestGoMermaidAndD2RasterizeToValidPNG(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		kind   Kind
		source string
		dark   bool
	}{
		{"mermaid-flowchart-light", KindMermaid, "graph LR\n  A[Start] --> B[End]\n", false},
		{"mermaid-flowchart-dark", KindMermaid, "flowchart TD\n  A --> B\n  B --> C\n", true},
		{"mermaid-sequence", KindMermaid, "sequenceDiagram\n  Alice->>Bob: Hello\n  Bob-->>Alice: Hi\n", false},
		{"mermaid-state", KindMermaid, "stateDiagram-v2\n  [*] --> Active\n  Active --> [*]\n", true},
		{"mermaid-class", KindMermaid, "classDiagram\n  Animal <|-- Duck\n  Animal : +int age\n", false},
		{"mermaid-er", KindMermaid, "erDiagram\n  USER ||--o{ ORDER : places\n", false},
		{"mermaid-pie", KindMermaid, "pie title Pets\n  \"Dogs\" : 60\n  \"Cats\" : 40\n", false},
		{"d2-light", KindD2, "x -> y: hello\ny -> z: world\n", false},
		{"d2-dark", KindD2, "a: API -> b: DB\n", true},
		{"raw-svg", KindSVG, `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"><rect width="120" height="60" fill="#336699"/></svg>`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkRasterizedPNG(t, Request{Kind: tc.kind, Source: tc.source, MaxCols: 80, MaxRows: 24, Dark: tc.dark})
		})
	}
}

func checkRasterizedPNG(t *testing.T, req Request) {
	t.Helper()
	svg, profile, err := renderDiagramSVG(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("renderDiagramSVG: %v", err)
	}
	img, err := rasterizeSVG(svg, profile, req.MaxCols, req.MaxRows)
	if err != nil {
		t.Fatalf("rasterizeSVG: %v\nsvg:\n%s", err, svg)
	}
	decoded, err := png.Decode(bytes.NewReader(img.png))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if decoded.Bounds().Empty() {
		t.Fatalf("invalid PNG bounds: %v", decoded.Bounds())
	}
	if !gridInBounds(img.cols, img.rows, req.MaxCols, req.MaxRows) {
		t.Fatalf("grid %dx%d outside %dx%d", img.cols, img.rows, req.MaxCols, req.MaxRows)
	}
}

func gridInBounds(cols, rows, maxCols, maxRows int) bool {
	return cols >= 1 && cols <= maxCols && rows >= 1 && rows <= maxRows
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x*7 + y*13) % 256), G: uint8((x*17 + y*3) % 256), B: uint8((x*5 + y*29) % 256), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestKittyFramingAndTeardown(t *testing.T) {
	t.Parallel()
	if _, _, err := EncodeKitty(makeTestPNG(t, 4, 4), 2141, 4, 2); err == nil {
		t.Fatal("EncodeKitty accepted markKittyID 2141 (< 10000)")
	}
	upload, lines, err := EncodeKitty(makeTestPNG(t, 8, 8), MinKittyImageID, 6, 3)
	if err != nil {
		t.Fatalf("EncodeKitty small: %v", err)
	}
	if !strings.HasPrefix(upload, "\x1b_Ga=T,U=1,f=100,q=2,i=10000,c=6,r=3,s=8,v=8;") || !strings.HasSuffix(upload, "\x1b\\") {
		t.Fatalf("unexpected small kitty header: %q", upload[:min(len(upload), 80)])
	}
	checkKittyPlaceholders(t, lines, MinKittyImageID, 6, 3)
	checkKittyMultiChunkAndDelete(t)
}

func checkKittyMultiChunkAndDelete(t *testing.T) {
	t.Helper()
	large := makeTestPNG(t, 160, 160)
	multiUpload, _, err := EncodeKitty(large, 10042, 20, 10)
	if err != nil {
		t.Fatalf("EncodeKitty large: %v", err)
	}
	if !strings.Contains(multiUpload, "a=T,U=1,f=100,q=2,i=10042,c=20,r=10,s=160,v=160,m=1;") {
		t.Fatalf("multi-chunk upload missing atomic m=1 header: %q", multiUpload[:min(len(multiUpload), 120)])
	}
	if !strings.Contains(multiUpload, "\x1b_Gm=0;") {
		t.Fatal("multi-chunk upload missing terminating m=0 chunk")
	}
	if got := reassembleKittyPayload(t, multiUpload); !bytes.Equal(got, large) {
		t.Fatalf("reassembled kitty payload len %d != %d", len(got), len(large))
	}
	if del := KittyDelete(10042); del != "\x1b_Ga=d,d=i,i=10042,q=2\x1b\\" {
		t.Fatalf("KittyDelete = %q, want d=i teardown", del)
	}
	if all := KittyDeleteAll([]uint32{10000, 10042}); all != "\x1b_Ga=d,d=i,i=10000,q=2\x1b\\\x1b_Ga=d,d=i,i=10042,q=2\x1b\\" {
		t.Fatalf("KittyDeleteAll = %q", all)
	}
}

func checkKittyPlaceholders(t *testing.T, lines []string, id uint32, cols, rows int) {
	t.Helper()
	if len(lines) != rows {
		t.Fatalf("placeholder rows = %d, want %d", len(lines), rows)
	}
	fg := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", (id>>16)&0xff, (id>>8)&0xff, id&0xff)
	for r, line := range lines {
		wantPrefix := fg + string(kitty.Placeholder) + string(kitty.Diacritic(r)) + string(kitty.Diacritic(0))
		if !strings.HasPrefix(line, wantPrefix) || !strings.HasSuffix(line, "\x1b[39m") {
			t.Fatalf("row %d framing invalid: %q", r, line)
		}
		if count := strings.Count(line, string(kitty.Placeholder)); count != cols {
			t.Fatalf("row %d placeholder count = %d, want %d", r, count, cols)
		}
	}
}

func reassembleKittyPayload(t *testing.T, seq string) []byte {
	t.Helper()
	var b64 strings.Builder
	for part := range strings.SplitSeq(seq, "\x1b\\") {
		if part == "" {
			continue
		}
		_, data, ok := strings.Cut(part, ";")
		if !ok {
			t.Fatalf("malformed kitty chunk %q", part)
		}
		b64.WriteString(data)
	}
	raw, err := base64.StdEncoding.DecodeString(b64.String())
	if err != nil {
		t.Fatalf("decode kitty base64: %v", err)
	}
	return raw
}

func TestItermFraming(t *testing.T) {
	t.Parallel()
	data := makeTestPNG(t, 12, 12)
	lines, err := EncodeIterm("d2.png", data, 10, 5)
	if err != nil {
		t.Fatalf("EncodeIterm: %v", err)
	}
	if len(lines) != 5 {
		t.Fatalf("iterm lines = %d, want 5", len(lines))
	}
	if !strings.HasPrefix(lines[0], "\x1b]1337;File=name=") || !strings.Contains(lines[0], ";inline=1;preserveAspectRatio=1;width=10;height=5:") || !strings.HasSuffix(lines[0], "\a") {
		t.Fatalf("unexpected iterm framing: %q", lines[0][:min(len(lines[0]), 140)])
	}
}

func mustRender(t *testing.T, r *Renderer, req Request) Result {
	t.Helper()
	res, err := r.Render(context.Background(), req)
	if err != nil {
		t.Fatalf("Render(%s/%s): %v", req.Kind, req.Proto, err)
	}
	return res
}

func requireKittyResult(t *testing.T, res Result, minID uint32) {
	t.Helper()
	if res.KittyID < minID || res.KittyUpload == "" || len(res.ImageLines) != res.ImageRows {
		t.Fatalf("unexpected kitty image result: id=%d rows=%d lines=%d err=%q", res.KittyID, res.ImageRows, len(res.ImageLines), res.ImageErr)
	}
}

func TestSubprocessWorkerRendersKittyAndItermEndToEnd(t *testing.T) {
	t.Parallel()
	r := NewRenderer(Options{Timeout: 10 * time.Second})
	mRes := mustRender(t, r, Request{Kind: KindMermaid, Source: "graph LR\n  A --> B\n", MaxCols: 60, MaxRows: 20, Proto: ProtoKitty, WantImage: true})
	if mRes.BoxArt == "" || MaxLineWidth(mRes.BoxArt) > 60 {
		t.Fatalf("unexpected box art: %q (err=%q)", mRes.BoxArt, mRes.BoxErr)
	}
	requireKittyResult(t, mRes, MinKittyImageID)
	dRes := mustRender(t, r, Request{Kind: KindD2, Source: "x -> y\n", MaxCols: 60, MaxRows: 20, Proto: ProtoKitty, WantImage: true})
	if dRes.BoxArt == "" {
		t.Fatalf("d2 box art empty (err=%q)", dRes.BoxErr)
	}
	requireKittyResult(t, dRes, mRes.KittyID+1)
	iRes := mustRender(t, r, Request{Kind: KindD2, Source: "x -> y\n", MaxCols: 60, MaxRows: 20, Proto: ProtoIterm, WantImage: true})
	if len(iRes.ImageLines) == 0 || !strings.HasPrefix(iRes.ImageLines[0], "\x1b]1337;File=") {
		t.Fatalf("d2 iterm result invalid: lines=%d err=%q", len(iRes.ImageLines), iRes.ImageErr)
	}
}

func TestWorkerKilledAndReapedOnDeadline(t *testing.T) {
	t.Parallel()
	var spawned atomic.Int64
	r := NewRenderer(Options{
		Args:    []string{testHangWorkerArg},
		Timeout: 200 * time.Millisecond,
	})
	r.onSpawn = func(pid int) { spawned.Store(int64(pid)) }

	start := time.Now()
	_, err := r.Render(context.Background(), Request{Kind: KindD2, Source: "a -> b\n", MaxCols: 80})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hung worker err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("hung worker took %s to abort", elapsed)
	}
	pid := int(spawned.Load())
	if pid <= 0 {
		t.Fatal("worker subprocess was never spawned")
	}
	if processAlive(pid) {
		t.Fatalf("worker pid %d is still alive after deadline kill", pid)
	}
}

func TestWorkerDeadlineClosesAReaderWithAnotherWriter(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, testHangWorkerArg)
	configureWorkerCmd(cmd)
	cmd.Stdout = writer
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	escape := time.AfterFunc(3*time.Second, func() { _ = writer.Close() })
	_, err = awaitWorker(ctx, cmd, reader)
	if !escape.Stop() {
		t.Fatal("the renderer needed the other writer to close before it could reap the worker")
	}
	if !errors.Is(err, context.DeadlineExceeded) || cmd.ProcessState == nil || processAlive(cmd.Process.Pid) {
		t.Fatalf("undrained reply: worker state %v, error %v", cmd.ProcessState, err)
	}
}

func TestWorkerDeadlineCoversExitAfterReply(t *testing.T) {
	t.Parallel()
	sent := filepath.Join(t.TempDir(), "sent")
	r := NewRenderer(Options{Args: []string{testRepliedWorkerArg, sent}, Timeout: time.Second})
	var pid int
	r.onSpawn = func(spawnedPID int) { pid = spawnedPID }
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	start := time.Now()
	_, err := r.Render(ctx, Request{Kind: KindD2, Source: "a -> b", MaxCols: 80})
	elapsed := time.Since(start)

	if marker, readErr := os.ReadFile(sent); readErr != nil || string(marker) != "sent" {
		t.Fatalf("worker did not finish its reply: %q, %v", marker, readErr)
	}
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || elapsed >= 3*time.Second {
		t.Fatalf("worker exit: render %v, parent %v, elapsed %s", err, ctx.Err(), elapsed)
	}
	if pid <= 0 || processAlive(pid) {
		t.Fatalf("worker %d was not started and reaped", pid)
	}
	if n := r.CacheLen(); n != 0 {
		t.Fatalf("cached %d results from a timed-out worker", n)
	}
}

func TestContentHashLRUCacheHitAndEviction(t *testing.T) {
	t.Parallel()
	var runs atomic.Int32
	r := NewRenderer(Options{
		CacheEntries: 2,
		RunFunc: func(_ context.Context, req Request, _ uint32) (Result, error) {
			return Result{BoxArt: fmt.Sprintf("%s#%d", req.Source, runs.Add(1))}, nil
		},
	})
	reqA := Request{Kind: KindD2, Source: "a -> b", MaxCols: 80}
	reqB := Request{Kind: KindD2, Source: "b -> c", MaxCols: 80}
	reqC := Request{Kind: KindD2, Source: "c -> d", MaxCols: 80}

	first := mustRender(t, r, reqA)
	second := mustRender(t, r, reqA)
	if first.BoxArt != second.BoxArt || runs.Load() != 1 {
		t.Fatalf("cache hit failed: runs=%d first=%q second=%q", runs.Load(), first.BoxArt, second.BoxArt)
	}
	_ = mustRender(t, r, reqB)
	_ = mustRender(t, r, reqA)
	_ = mustRender(t, r, reqC)
	if r.CacheLen() != 2 || runs.Load() != 3 {
		t.Fatalf("after 3 distinct keys: cache=%d runs=%d, want 2 and 3", r.CacheLen(), runs.Load())
	}
	_ = mustRender(t, r, reqA)
	if runs.Load() != 3 {
		t.Fatalf("MRU entry A was unexpectedly evicted: runs=%d", runs.Load())
	}
	_ = mustRender(t, r, reqB)
	if runs.Load() != 4 {
		t.Fatalf("LRU entry B was not evicted: runs=%d, want 4", runs.Load())
	}
}

func TestSourceLimitAndUnsupportedKind(t *testing.T) {
	t.Parallel()
	var runs atomic.Int32
	r := NewRenderer(Options{
		RunFunc: func(context.Context, Request, uint32) (Result, error) {
			runs.Add(1)
			return Result{}, nil
		},
	})
	if _, err := r.Render(context.Background(), Request{Kind: KindD2, Source: strings.Repeat("a", SourceLimit+1)}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized source err = %v, want ErrTooLarge", err)
	}
	if _, err := r.Render(context.Background(), Request{Kind: Kind("nomnoml"), Source: "[A]->[B]"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("nomnoml err = %v, want ErrUnsupported", err)
	}
	if runs.Load() != 0 {
		t.Fatalf("rejected requests invoked worker %d times", runs.Load())
	}
}

func TestFitImageGridUsesHiDPI20x40Geometry(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name             string
		w, h             float64
		maxCols, maxRows int
		wantCols         int
		wantRows         int
		wantPxW          int
		wantPxH          int
	}{
		{"small", 120, 60, 80, 24, 12, 3, 240, 120},
		{"medium", 400, 200, 80, 24, 40, 10, 800, 400},
		{"wide-clamped", 1600, 800, 80, 24, 80, 20, 1600, 800},
		{"tight", 400, 200, 20, 10, 20, 5, 400, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cols, rows, scale := fitImageGrid(tc.w, tc.h, tc.maxCols, tc.maxRows)
			if cols != tc.wantCols || rows != tc.wantRows {
				t.Fatalf("fitImageGrid(%v,%v) grid = %dx%d, want %dx%d", tc.w, tc.h, cols, rows, tc.wantCols, tc.wantRows)
			}
			gotW, gotH := int(tc.w*float64(scale)), int(tc.h*float64(scale))
			if gotW != tc.wantPxW || gotH != tc.wantPxH {
				t.Fatalf("fitImageGrid(%v,%v) pixels = %dx%d (scale=%v), want %dx%d (20x40 per cell)", tc.w, tc.h, gotW, gotH, scale, tc.wantPxW, tc.wantPxH)
			}
		})
	}
	assertRasterized20x40SVG(t)
}

func assertRasterized20x40SVG(t *testing.T) {
	t.Helper()
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"><rect width="120" height="60" fill="#18191b"/></svg>`
	img, err := rasterizeSVG([]byte(svg), 0, 80, 24)
	if err != nil {
		t.Fatalf("rasterizeSVG: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(img.png))
	if err != nil {
		t.Fatalf("png.DecodeConfig: %v", err)
	}
	if cfg.Width != 240 || cfg.Height != 120 || img.cols != 12 || img.rows != 3 {
		t.Fatalf("rasterized 120x60 SVG = %dx%d over %dx%d cells, want 240x120 over 12x3 cells", cfg.Width, cfg.Height, img.cols, img.rows)
	}
}

type paletteExpectation struct {
	name     string
	expected []string
}

func TestDiagramsUseAllFourDesignPalettesWithoutPurple(t *testing.T) {
	t.Parallel()
	palettes := []paletteExpectation{
		{PaletteNight, []string{"#111113", "#18191b", "#cecdc3", "#da702c"}},
		{PaletteSoftNight, []string{"#212225", "#272a2d", "#cecdc3", "#ec8b49"}},
		{PaletteDay, []string{"#fffcf0", "#e6e4d9", "#100f0f", "#71320d"}},
		{PaletteSoftDay, []string{"#e6e4d9", "#fffcf0", "#100f0f", "#71320d"}},
	}
	kinds := []struct {
		kind   Kind
		source string
	}{
		{KindMermaid, "graph LR\n  A[Alpha] --> B[Beta]\n"},
		{KindD2, "a: Alpha -> b: Beta\n"},
	}
	for _, kind := range kinds {
		for _, pal := range palettes {
			t.Run(string(kind.kind)+"/"+pal.name, func(t *testing.T) {
				t.Parallel()
				checkDiagramPalette(t, kind.kind, kind.source, pal)
			})
		}
	}
}

func checkDiagramPalette(t *testing.T, kind Kind, source string, pal paletteExpectation) {
	t.Helper()
	forbidden := []string{"#cba6f7", "#1e1e2e", "#313244", "#ececff", "#9370db", "#2b2b40", "#1f2020"}
	req := Request{Kind: kind, Source: source, MaxCols: 80, MaxRows: 24, Palette: pal.name}
	svg, profile, err := renderDiagramSVG(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("renderDiagramSVG: %v", err)
	}
	assertPaletteSVGColors(t, string(kind)+"/"+pal.name, strings.ToLower(string(svg)), pal.expected, forbidden)
	img, err := rasterizeSVG(svg, profile, req.MaxCols, req.MaxRows)
	if err != nil {
		t.Fatalf("rasterizeSVG: %v", err)
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(img.png)); err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		t.Fatalf("invalid PNG %+v err=%v", cfg, err)
	}
}

func assertPaletteSVGColors(t *testing.T, label, lower string, expected, forbidden []string) {
	t.Helper()
	for _, want := range expected {
		if !strings.Contains(lower, want) {
			t.Fatalf("%s SVG missing design hex %s", label, want)
		}
	}
	for _, bad := range forbidden {
		if strings.Contains(lower, bad) {
			t.Fatalf("%s SVG contains forbidden purple/mauve hex %s", label, bad)
		}
	}
}

func TestPaletteCacheKeyAndWireRoundTrip(t *testing.T) {
	t.Parallel()
	keys := make(map[[32]byte]string, 4)
	for _, pal := range []string{PaletteNight, PaletteSoftNight, PaletteDay, PaletteSoftDay} {
		req := Request{Kind: KindD2, Source: "a -> b", Palette: pal}
		key := CacheKey(req)
		if prev, dup := keys[key]; dup {
			t.Fatalf("palette %q shares cache key with %q", pal, prev)
		}
		keys[key] = pal
		encoded, err := encodeWireRequest(wireRequest{Kind: string(req.Kind), Source: req.Source, Palette: pal})
		if err != nil {
			t.Fatalf("encodeWireRequest(%s): %v", pal, err)
		}
		decoded, err := decodeWireRequest(encoded)
		if err != nil || decoded.Palette != pal {
			t.Fatalf("decodeWireRequest(%s) = %q, err=%v", pal, decoded.Palette, err)
		}
	}
}
