package failure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

type mapMasker struct {
	replacements map[string]string
	fail         bool
}

func (m mapMasker) MaskWithError(text string) (string, error) {
	if m.fail {
		return "", errors.New("masker down")
	}
	out := text
	for from, to := range m.replacements {
		out = strings.ReplaceAll(out, from, to)
	}
	return out, nil
}

func testWorkspace() string {
	return filepath.ToSlash("/home/test/projx9")
}

func testInput() Input {
	return Input{
		Product:     "dalgona",
		Version:     "1.2.3",
		Class:       ClassTool,
		Tool:        "exec",
		Err:         errors.New("boom"),
		Args:        `{"command":"ls"}`,
		Output:      "ok",
		Workspace:   testWorkspace(),
		Origin:      OriginMain,
		Correlation: Correlation{Session: "sess-1", Turn: "turn-1", CallID: "call-1"},
	}
}

func buildOrFail(t *testing.T, input Input, masker Masker) Record {
	t.Helper()
	record, err := Build(context.Background(), input, masker)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return record
}

func TestBuildMasksDecodedArguments(t *testing.T) {
	workspace := testWorkspace()
	masker := mapMasker{replacements: map[string]string{"s3cr3t": "XX"}}
	input := testInput()
	input.Tool = "patch"
	input.Args = `{"path":"s3cr3t-key","mode":"edit","token":"s3cr3t","plain":"sk-ant-abcdef0123456789ABCD"}`
	input.Workspace = workspace
	record := buildOrFail(t, input, masker)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(record.Args), &decoded); err != nil {
		t.Fatalf("record args are not JSON: %v", err)
	}
	encoded, _ := json.Marshal(decoded)
	text := string(encoded)
	for _, forbidden := range []string{"s3cr3t", "sk-ant-abcdef0123456789ABCD"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("secret %q survived in %q", forbidden, text)
		}
	}
	if !strings.Contains(text, "[redacted]") {
		t.Fatalf("expected scanner redaction in %q", text)
	}
}

func TestBuildContentFreeOnMaskError(t *testing.T) {
	input := testInput()
	input.FailingStep = &FailureStep{SchemaVersion: 1, Status: StatusReady}
	record, err := Build(context.Background(), input, mapMasker{fail: true})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	assertContentFreeRecord(t, record)
	assertContentFreeAttachment(t, record)
	if !record.Reportable {
		t.Fatal("content-free dalgona main record stays reportable")
	}
	assertNilMaskerFallback(t, input)
}

func assertContentFreeRecord(t *testing.T, record Record) {
	t.Helper()
	if !record.ContentFree {
		t.Fatal("expected content-free record")
	}
	if record.Error != "failure details withheld: masking failed" {
		t.Fatalf("error = %q", record.Error)
	}
	if record.Args != "" || record.Output != "" || len(record.Stack) != 0 {
		t.Fatalf("content-free record leaks details: %+v", record)
	}
}

func assertContentFreeAttachment(t *testing.T, record Record) {
	t.Helper()
	step := record.FailingStep
	if step == nil {
		t.Fatalf("content-free attachment = %+v", record.FailingStep)
	}
	if step.Status != StatusUnavailable || step.Reason != "failure case unavailable: masking failed" {
		t.Fatalf("content-free attachment = %+v", record.FailingStep)
	}
	if step.Call != nil {
		t.Fatalf("content-free attachment = %+v", record.FailingStep)
	}
}

func assertNilMaskerFallback(t *testing.T, input Input) {
	t.Helper()
	nilRecord, err := Build(context.Background(), input, nil)
	if err != nil {
		t.Fatalf("Build nil masker: %v", err)
	}
	if !nilRecord.ContentFree {
		t.Fatal("nil masker must select content-free fallback")
	}
}

func TestBuildBoundsAndPaths(t *testing.T) {
	workspace := testWorkspace()
	masker := mapMasker{}
	input := testInput()
	input.Err = errors.New("denied: /etc/passwd and \"" + workspace + "/some dir/file.txt\" and C:\\secrets\\k and \\\\host\\share and https://user@example.com/viewed?x=1#frag and person@example.com and COLOR=blue and " + strings.Repeat("e", 5000))
	input.Output = "read " + workspace + "/a.txt then kept relative docs/guide.md and " + strings.Repeat("o", 5000)
	input.Args = `{"command":"ls docs/guide.md"}`
	record := buildOrFail(t, input, masker)
	if len(record.Error) > maxErrorBytes {
		t.Fatalf("error exceeds limit: %d", len(record.Error))
	}
	if !strings.Contains(record.Error, truncatedMarker) {
		t.Fatal("error must carry the truncation marker")
	}
	if len(record.Output) > maxOutputBytes {
		t.Fatalf("output exceeds limit: %d", len(record.Output))
	}
	text := record.Error + "\n" + record.Args
	for _, forbidden := range []string{"/etc/passwd", "C:\\secrets\\k", "host\\share", "user@example.com", "?x=1", "#frag", "COLOR=blue", workspace} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("forbidden text %q survives in %q", forbidden, text)
		}
	}
	for _, required := range []string{"[path]", "docs/guide.md", "COLOR=[redacted]"} {
		if !strings.Contains(text, required) {
			t.Fatalf("expected %q in %q", required, text)
		}
	}
	if !strings.Contains(text, `"some dir/file.txt"`) {
		t.Fatalf("workspace path with spaces must relativize: %q", text)
	}
}

func TestBuildOriginPolicy(t *testing.T) {
	cases := []struct {
		product string
		origin  Origin
		want    bool
	}{
		{"dalgona", OriginMain, true},
		{"dalgona", OriginSide, false},
		{"dalgona", OriginDoctor, false},
		{"dalgona", OriginTest, false},
		{"dal", OriginMain, false},
		{"dal", OriginSide, false},
	}
	for _, tc := range cases {
		input := testInput()
		input.Product = tc.product
		input.Origin = tc.origin
		record := buildOrFail(t, input, mapMasker{})
		if record.Reportable != tc.want {
			t.Errorf("product %s origin %s reportable = %v, want %v", tc.product, tc.origin, record.Reportable, tc.want)
		}
	}
	for _, input := range []Input{
		func() Input { in := testInput(); in.Product = "other"; return in }(),
		func() Input { in := testInput(); in.Class = "nope"; return in }(),
		func() Input { in := testInput(); in.Origin = "nope"; return in }(),
		func() Input { in := testInput(); in.ID = "short"; return in }(),
	} {
		if _, err := Build(context.Background(), input, mapMasker{}); err == nil || err.Error() != "failure: invalid record" {
			t.Errorf("expected invalid record, got %v", err)
		}
	}
}

func TestFingerprintNormalization(t *testing.T) {
	frames := func(file string, line int) []Frame {
		return []Frame{{Function: "github.com/gosuda/dalgona/internal/agent/worker.runCall", File: file, Line: line}}
	}
	base := testInput()
	base.Frames = frames("/home/alice/checkout/internal/agent/tools.go", 10)
	baseRecord := buildOrFail(t, base, mapMasker{})
	other := testInput()
	other.Version = "9.9.9"
	other.Frames = frames("/home/bob/work/internal/agent/tools.go", 999)
	otherRecord := buildOrFail(t, other, mapMasker{})
	if baseRecord.Fingerprint != otherRecord.Fingerprint {
		t.Fatal("version, line and machine root must not change the fingerprint")
	}
	changed := testInput()
	changed.Frames = frames("/home/alice/checkout/internal/agent/other.go", 10)
	changedRecord := buildOrFail(t, changed, mapMasker{})
	if baseRecord.Fingerprint == changedRecord.Fingerprint {
		t.Fatal("application frame change must change the fingerprint")
	}
	for _, mutate := range []func(*Input){
		func(in *Input) { in.Product = "dal" },
		func(in *Input) { in.Class = ClassModel },
		func(in *Input) { in.Tool = "read" },
	} {
		alt := testInput()
		alt.Frames = frames("/home/alice/checkout/internal/agent/tools.go", 10)
		mutate(&alt)
		altRecord := buildOrFail(t, alt, mapMasker{})
		if baseRecord.Fingerprint == altRecord.Fingerprint {
			t.Fatal("product, class and tool enter the fingerprint")
		}
	}
	empty := testInput()
	emptyRecord := buildOrFail(t, empty, mapMasker{})
	if !strings.HasPrefix(emptyRecord.Fingerprint, "") || len(emptyRecord.Fingerprint) != 64 {
		t.Fatalf("fingerprint must be 64 lowercase hex, got %q", emptyRecord.Fingerprint)
	}
}

func TestModuleCacheFrameFingerprint(t *testing.T) {
	modded := testInput()
	modded.Frames = []Frame{{Function: "example.com/mod/agent@v1.2.3/worker.runCall", File: "/home/alice/go/pkg/mod/example.com/mod/agent@v1.2.3/tools.go", Line: 4}}
	modRecord := buildOrFail(t, modded, mapMasker{})
	if len(modRecord.Stack) != 1 || modRecord.Stack[0].File != "[external]/tools.go" {
		t.Fatalf("module cache frame = %+v, want file [external]/tools.go", modRecord.Stack)
	}
	modSum := sha256.Sum256([]byte("failure-v1\x00dalgona\x00tool\x00exec\x00example.com/mod/agent@v1.2.3/worker.runCall@[external]/tools.go"))
	if want := hex.EncodeToString(modSum[:]); modRecord.Fingerprint != want {
		t.Fatalf("module cache fingerprint = %s, want %s", modRecord.Fingerprint, want)
	}
}

func TestFrameFileClasses(t *testing.T) {
	goroot := runtime.GOROOT() //nolint:staticcheck // the mapper compares against the same build-time GOROOT
	cases := []struct {
		name string
		file string
		want string
	}{
		{"trimpath module", "github.com/gosuda/dalgona/internal/dal/agent/worker.go", "internal/dal/agent/worker.go"},
		{"trimpath module command", "github.com/gosuda/dalgona/cmd/dal/main.go", "cmd/dal/main.go"},
		{"trimpath std", "net/http/server.go", "std/net/http/server.go"},
		{"trimpath std internal", "internal/poll/fd_unix.go", "std/internal/poll/fd_unix.go"},
		{"trimpath std assembly", "internal/bytealg/equal_amd64.s", "std/internal/bytealg/equal_amd64.s"},
		{"trimpath std vendor", "vendor/golang.org/x/net/http2/hpack/hpack.go", "std/vendor/golang.org/x/net/http2/hpack/hpack.go"},
		{"trimpath dependency", "golang.org/x/sys@v0.50.0/unix/fcntl.go", "[external]/fcntl.go"},
		{"trimpath dependency root", "github.com/coder/websocket@v1.8.15/compress.go", "[external]/compress.go"},
		{"trimpath unversioned module", "example.com/replaced/mod/x.go", "[external]/x.go"},
		{"trimpath parent escape", "../../alice/secret/x.go", "[external]/x.go"},
		{"generated bare file", "_cgo_gotypes.go", "[external]/_cgo_gotypes.go"},
		{"autogenerated", "<autogenerated>", "[external]/<autogenerated>"},
		{"empty", "", ""},
		{"checkout module", moduleRoot + "internal/dal/agent/worker.go", "internal/dal/agent/worker.go"},
		{"checkout module command", moduleRoot + "cmd/dal/main.go", "cmd/dal/main.go"},
		{"checkout std", filepath.Join(goroot, "src", "net", "http", "server.go"), "std/net/http/server.go"},
		{"module cache", "/home/alice/go/pkg/mod/golang.org/x/sys@v0.50.0/unix/fcntl.go", "[external]/fcntl.go"},
		{"module cache with module-like directory", "/home/alice/go/pkg/mod/example.com/mod@v1.2.3/cmd/tool/main.go", "[external]/main.go"},
		{"trimpath dependency with module-like directory", "example.com/mod@v1.2.3/internal/dal/x.go", "[external]/x.go"},
		{"unknown absolute", "/home/alice/work/src/widget/x.go", "[external]/x.go"},
		{"unknown drive absolute", "C:/Users/alice/other/x.go", "[external]/x.go"},
	}
	for _, tc := range cases {
		got := normalizeFrames([]Frame{{Function: "example.com/p.f", File: tc.file, Line: 1}})
		if len(got) != 1 || got[0].File != tc.want {
			t.Errorf("%s: file %q maps to %+v, want %q", tc.name, tc.file, got, tc.want)
			continue
		}
		again := normalizeFrames(got)
		if len(again) != 1 || again[0].File != tc.want {
			t.Errorf("%s: mapped file %q maps again to %+v", tc.name, tc.want, again)
		}
	}
}

func skipModuleDir(root, path string, entry os.DirEntry) bool {
	return entry.IsDir() && path != root && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules")
}

func moduleGoFiles(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..", "..", "..")
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if skipModuleDir(root, path, entry) {
			return filepath.SkipDir
		}
		if !entry.IsDir() && strings.HasSuffix(path, ".go") {
			files = append(files, filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator))))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(files, "internal/dal/failure/failure.go") {
		t.Fatalf("module walk missed this package among %d files", len(files))
	}
	return files
}

func TestModuleFilesKeepRelativePath(t *testing.T) {
	for _, rel := range moduleGoFiles(t) {
		for _, file := range []string{rel, "github.com/gosuda/dalgona/" + rel, moduleRoot + rel} {
			got := normalizeFrames([]Frame{{Function: "example.com/p.f", File: file, Line: 1}})
			if len(got) != 1 || got[0].File != rel {
				t.Errorf("module file %q maps to %+v, want %q", file, got, rel)
			}
		}
	}
}

func TestOutsideFilesMapToExternalBase(t *testing.T) {
	for file, want := range map[string]string{
		"/home/dal/src/github.com/acme/tool/x.go":        "[external]/x.go",
		"/home/alice/dal/checkout/llm/retry.go":          "[external]/retry.go",
		"/home/alice/llmstub/checkout/llmstub/server.go": "[external]/server.go",
		"/srv/cmd/tool/main.go":                          "[external]/main.go",
		"/srv/site/assets/app.go":                        "[external]/app.go",
	} {
		got := normalizeFrames([]Frame{{Function: "example.com/p.f", File: file, Line: 1}})
		if len(got) != 1 || got[0].File != want {
			t.Errorf("outside file %q maps to %+v, want %q", file, got, want)
		}
	}
}

func TestRecordJSONMembers(t *testing.T) {
	record := buildOrFail(t, testInput(), mapMasker{})
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]any
	if err := json.Unmarshal(encoded, &members); err != nil {
		t.Fatal(err)
	}
	want := []string{"schemaVersion", "id", "time", "product", "version", "os", "arch", "class", "tool", "error", "stack", "args", "output", "fingerprint", "contentFree", "reportable", "failingStep"}
	if len(members) != len(want) {
		t.Fatalf("members = %v", members)
	}
	for _, key := range want {
		if _, ok := members[key]; !ok {
			t.Fatalf("missing member %s in %v", key, members)
		}
	}
}

func testStore(t *testing.T, product string, notice *strings.Builder) *Store {
	t.Helper()
	opts := Options{Home: t.TempDir(), Product: product, Version: "1.0", Masker: mapMasker{}}
	if notice != nil {
		opts.Notice = notice
	}
	store, err := Open(context.Background(), opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return store
}

func captureRecord(t *testing.T, store *Store, input Input) Record {
	t.Helper()
	record, err := store.Capture(t.Context(), input)
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	return record
}

func TestCaptureAtomicPublication(t *testing.T) {
	var notice strings.Builder
	store := testStore(t, "dalgona", &notice)
	input := testInput()
	input.ID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	input.Time = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	record := captureRecord(t, store, input)
	assertRecordFilePrivate(t, store.dir, record.ID)
	assertNoStagingLeft(t, store.dir)
	assertCaptureIdempotent(t, store, input, record, &notice)
}

func assertRecordFilePrivate(t *testing.T, dir, id string) {
	t.Helper()
	info, err := os.Lstat(filepath.Join(dir, "failure-"+id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode = %v", info.Mode())
	}
	dirInfo, dirErr := os.Lstat(dir)
	if dirErr != nil {
		t.Fatal(dirErr)
	}
	if runtime.GOOS != "windows" && dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v", dirInfo.Mode())
	}
}

func assertNoStagingLeft(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".pending-") {
			t.Fatalf("staging file left behind: %s", entry.Name())
		}
	}
}

func assertCaptureIdempotent(t *testing.T, store *Store, input Input, record Record, notice *strings.Builder) {
	t.Helper()
	again, err := store.Capture(context.Background(), input)
	if err != nil {
		t.Fatalf("second Capture: %v", err)
	}
	if again.Fingerprint != record.Fingerprint {
		t.Fatal("idempotent capture must reuse the frozen record")
	}
	if !strings.Contains(notice.String(), "failure recorded; run dalgona failures") {
		t.Fatalf("notice = %q", notice.String())
	}
	listed, err := store.List(context.Background(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != record.ID {
		t.Fatalf("list = %+v", listed)
	}
}

func TestCaptureIDConflict(t *testing.T) {
	home := t.TempDir()
	firstStore, err := Open(context.Background(), Options{Home: home, Product: "dalgona", Masker: mapMasker{}})
	if err != nil {
		t.Fatal(err)
	}
	first := testInput()
	first.ID = "0123456789abcdef0123456789abcdef"
	first.Time = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	if _, captureErr := firstStore.Capture(context.Background(), first); captureErr != nil {
		t.Fatal(captureErr)
	}
	secondStore, err := Open(context.Background(), Options{Home: home, Product: "dalgona", Masker: mapMasker{}})
	if err != nil {
		t.Fatal(err)
	}
	second := first
	second.Err = errors.New("different failure")
	second.Time = first.Time.Add(time.Second)
	_, err = secondStore.Capture(context.Background(), second)
	if err == nil || err.Error() != "failure: occurrence id conflict" {
		t.Fatalf("err = %v", err)
	}
}

func writeRawRecord(t *testing.T, dir, id string, at time.Time) {
	t.Helper()
	record := Record{SchemaVersion: 1, ID: id, Time: at, Product: "dal", Version: "unknown", OS: "linux", Arch: "amd64", Class: ClassRuntime, Fingerprint: "abc"}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "failure-"+id+".json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCapturePreservesHistoryWhenTheDestinationIsUnreadable(t *testing.T) {
	t.Parallel()
	for name, destination := range map[string]func(string) string{"record": recordFilename, "correlation": localFilename} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkRejectedCapture(t, destination)
		})
	}
}

func checkRejectedCapture(t *testing.T, destination func(string) string) {
	t.Helper()
	var notice strings.Builder
	store := testStore(t, "dal", &notice)
	previous := strings.Repeat("1", 32)
	writeRawRecord(t, store.dir, previous, store.now().Add(-15*24*time.Hour))
	input := testInput()
	input.Product, input.ID = "dal", strings.Repeat("2", 32)
	if err := os.Mkdir(filepath.Join(store.dir, destination(input.ID)), 0o700); err != nil {
		t.Fatal(err)
	}

	_, err := store.Capture(t.Context(), input)
	if err == nil || !strings.Contains(notice.String(), "details were not written") {
		t.Fatalf("capture of an unreadable destination returned %v, notice %q", err, notice.String())
	}
	records, err := store.List(t.Context(), Query{ID: previous})
	if err != nil || len(records) != 1 || records[0].ID != previous {
		t.Fatalf("rejected capture evicted the previous record: %v, %v", records, err)
	}
	if _, err = os.Lstat(filepath.Join(store.dir, localFilename(input.ID)+".tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed capture staged a sidecar: %v", err)
	}
	assertNoStagingLeft(t, store.dir)
}

func TestCaptureRetriesRequireBothFiles(t *testing.T) {
	t.Parallel()
	var notice strings.Builder
	store := testStore(t, "dalgona", &notice)
	input := testInput()
	input.ID = strings.Repeat("3", 32)
	record := captureRecord(t, store, input)
	sidecar := filepath.Join(store.dir, localFilename(record.ID))
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sidecar, 0o700); err != nil {
		t.Fatal(err)
	}
	notice.Reset()
	if _, err := store.Capture(t.Context(), input); err == nil || !strings.Contains(notice.String(), "details were not written") {
		t.Fatalf("retry hid a broken sidecar: %v, %q", err, notice.String())
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	notice.Reset()
	again := captureRecord(t, store, input)
	if again.Fingerprint != record.Fingerprint || notice.Len() != 0 {
		t.Fatalf("repair changed the occurrence or repeated its notice: %q, %q", again.Fingerprint, notice.String())
	}
	assertLocalCorrelation(t, store, record)
}

func TestCaptureRetryFinishesInterruptedRotation(t *testing.T) {
	t.Parallel()
	var notice strings.Builder
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	opts := Options{Home: t.TempDir(), Product: "dal", Masker: mapMasker{}, Notice: &notice, Now: func() time.Time { return now }}
	store, err := Open(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	input := testInput()
	input.Product, input.ID, input.Time = opts.Product, strings.Repeat("b", 32), now.Add(-time.Minute)
	captureRecord(t, store, input)
	seedRecentHistory(t, store.dir, input.Time)
	notice.Reset()

	reopened, err := Open(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	assertPublicRecordRestored(t, reopened, input, &notice)
}

func TestCaptureRestorationCountsUnrelatedOrphanBytes(t *testing.T) {
	t.Parallel()
	var notice strings.Builder
	store := testStore(t, "dalgona", &notice)
	input := testInput()
	input.ID, input.Time = strings.Repeat("a", 32), store.now().UTC()
	other := input
	other.ID, other.Correlation.CallID = strings.Repeat("b", 32), "other-call"
	captureRecord(t, store, other)
	if err := os.Remove(filepath.Join(store.dir, recordFilename(other.ID))); err != nil {
		t.Fatal(err)
	}
	wantCount := seedRestorationOneByteOverLimit(t, store, input, other.ID)
	notice.Reset()

	captureRecord(t, store, input)
	summary, err := store.Summary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if summary.Bytes > maxCommitted || summary.Count != wantCount {
		t.Fatalf("restoration retained %d bytes and %d records, want at most %d bytes and exactly %d records", summary.Bytes, summary.Count, maxCommitted, wantCount)
	}
	local, err := store.Local(t.Context(), other.ID)
	if err != nil || local.Correlation != other.Correlation {
		t.Fatalf("unrelated orphan correlation = %+v, %v", local.Correlation, err)
	}
	assertRestoredPair(t, store, input, &notice)
}

func TestCaptureRefusesMissingPlannedEviction(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()
	old, input := testInput(), testInput()
	old.ID, old.Time = strings.Repeat("a", 32), now.Add(-2*time.Hour)
	input.ID, input.Time = strings.Repeat("b", 32), now
	path := filepath.Join(home, "failures", recordFilename(old.ID))
	var remove bool
	clock := func() time.Time {
		if remove {
			remove = false
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		return now
	}
	store, err := Open(t.Context(), Options{Home: home, Product: input.Product, Masker: mapMasker{}, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	captureRecord(t, store, old)
	seedRestorationOneByteOverLimit(t, store, input, old.ID)
	remove = true
	if _, err = store.Capture(t.Context(), input); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credited an unremoved sidecar: got %v, want a missing eviction error", err)
	}
	local, err := store.Local(t.Context(), old.ID)
	if err != nil || local.Correlation != old.Correlation {
		t.Fatalf("unpaired metadata changed: %+v, %v", local.Correlation, err)
	}
	captureRecord(t, store, input)
	summary, err := store.Summary(t.Context())
	if err != nil || summary.Bytes > maxCommitted {
		t.Fatalf("retry after lost eviction retained %d bytes: %v", summary.Bytes, err)
	}
}

func TestCaptureDoesNotRemoveReplacementDuringEviction(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	old, input := testInput(), testInput()
	old.ID, old.Time = strings.Repeat("c", 32), now.Add(-15*24*time.Hour)
	input.ID, input.Time = strings.Repeat("d", 32), now
	path := filepath.Join(home, "failures", recordFilename(old.ID))
	var replace bool
	clock := func() time.Time {
		if replace {
			replace = false
			if err := os.Rename(path, filepath.Join(home, "saved")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("replacement"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return now
	}
	store, err := Open(t.Context(), Options{Home: home, Product: input.Product, Masker: mapMasker{}, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	previous := captureRecord(t, store, old)
	replace = true
	if _, err := store.Capture(t.Context(), input); !errors.Is(err, errOccurrenceConflict) {
		t.Fatalf("changed eviction target: got %v, want conflict", err)
	}
	if contents, err := os.ReadFile(path); err != nil || string(contents) != "replacement" {
		t.Fatalf("replacement changed: %q, %v", contents, err)
	}
	assertLocalCorrelation(t, store, previous)
}

func seedRestorationOneByteOverLimit(t *testing.T, store *Store, input Input, orphanID string) int {
	t.Helper()
	record := captureRecord(t, store, input)
	remaining := int64(maxCommitted + 1)
	for _, name := range []string{recordFilename(record.ID), localFilename(record.ID), localFilename(orphanID)} {
		info, err := os.Stat(filepath.Join(store.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		remaining -= info.Size()
	}
	if err := os.Remove(filepath.Join(store.dir, recordFilename(record.ID))); err != nil {
		t.Fatal(err)
	}
	record.Time = record.Time.Add(-time.Hour)
	padded := bytes.Repeat([]byte{' '}, maxRecordBytes)
	count := 0
	for remaining > 0 {
		count++
		record.ID = fmt.Sprintf("%032x", count)
		encoded, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		size := min(remaining, int64(maxRecordBytes))
		if int64(len(encoded)) > size {
			t.Fatalf("record needs %d bytes, only %d available", len(encoded), size)
		}
		copy(padded, encoded)
		if err := os.WriteFile(filepath.Join(store.dir, recordFilename(record.ID)), padded[:size], 0o600); err != nil {
			t.Fatal(err)
		}
		remaining -= size
	}
	return count
}

func TestCaptureRestoresPublicRecordAtCapacity(t *testing.T) {
	t.Parallel()
	t.Run("same store", func(t *testing.T) {
		t.Parallel()
		var notice strings.Builder
		store, input := orphanedRecordAtCapacity(t, &notice)
		assertPublicRecordRestored(t, store, input, &notice)
	})
	t.Run("reopened store", func(t *testing.T) {
		t.Parallel()
		var notice strings.Builder
		store, input := orphanedRecordAtCapacity(t, &notice)
		reopened, err := Open(t.Context(), Options{Home: filepath.Dir(store.dir), Product: input.Product, Masker: mapMasker{}, Notice: &notice})
		if err != nil {
			t.Fatal(err)
		}
		assertPublicRecordRestored(t, reopened, input, &notice)
	})
}

func orphanedRecordAtCapacity(t *testing.T, notice *strings.Builder) (*Store, Input) {
	t.Helper()
	store := testStore(t, "dal", notice)
	input := testInput()
	input.Product, input.ID, input.Time = "dal", strings.Repeat("a", 32), store.now().UTC()
	record := captureRecord(t, store, input)
	if err := os.Remove(filepath.Join(store.dir, recordFilename(record.ID))); err != nil {
		t.Fatal(err)
	}
	seedRecentHistory(t, store.dir, input.Time)
	notice.Reset()
	return store, input
}

func seedRecentHistory(t *testing.T, dir string, at time.Time) {
	t.Helper()
	for i := range maxRecords {
		writeRawRecord(t, dir, fmt.Sprintf("%032x", i+1), at.Add(time.Duration(i-maxRecords)*time.Minute))
	}
}

func assertPublicRecordRestored(t *testing.T, store *Store, input Input, notice *strings.Builder) {
	t.Helper()
	assertRetentionCap(t, store, input)
	assertRestoredPair(t, store, input, notice)
}

func assertRestoredPair(t *testing.T, store *Store, input Input, notice *strings.Builder) {
	t.Helper()
	if notice.Len() != 0 {
		t.Fatalf("restoration repeated the notice: %q", notice.String())
	}
	records, err := store.List(t.Context(), Query{ID: input.ID})
	if err != nil || len(records) != 1 {
		t.Fatalf("restored occurrence %s = %+v, %v", input.ID, records, err)
	}
	record := records[0]
	if record.ID != input.ID || !record.Time.Equal(input.Time) || record.Error != input.Err.Error() {
		t.Fatalf("restoration changed the occurrence: %+v", record)
	}
	assertLocalCorrelation(t, store, record)
}

func TestFailureRetention(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	home := t.TempDir()
	store, err := Open(context.Background(), Options{Home: home, Product: "dal", Masker: mapMasker{}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	base := now.Add(-10 * 24 * time.Hour)
	seedRetentionHistory(t, store.dir, base)
	input := testInput()
	input.Product = "dal"
	input.Time = base.Add(261 * time.Hour)
	assertRetentionCap(t, store, input)
	assertStaleRecordRotated(t)
}

func seedRetentionHistory(t *testing.T, dir string, base time.Time) {
	t.Helper()
	for i := range 260 {
		writeRawRecord(t, dir, fmt.Sprintf("%032x", i+1), base.Add(time.Duration(i)*time.Hour))
	}
}

func assertRetentionCap(t *testing.T, store *Store, input Input) {
	t.Helper()
	if got := captureRecord(t, store, input); !got.Time.Equal(input.Time) {
		t.Fatalf("capture returned time %v, want %v", got.Time, input.Time)
	}
	summary, err := store.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if summary.Count != 256 {
		t.Fatalf("count = %d, want 256", summary.Count)
	}
	if _, err := store.List(context.Background(), Query{ID: fmt.Sprintf("%032x", 1)}); err == nil || err.Error() != "failure: record not found" {
		t.Fatalf("err = %v", err)
	}
}

func assertStaleRecordRotated(t *testing.T) {
	t.Helper()
	stale := testStore(t, "dal", nil)
	writeRawRecord(t, stale.dir, strings.Repeat("1", 32), time.Now().Add(-15*24*time.Hour).UTC())
	fresh := testInput()
	fresh.Product = "dal"
	if _, err := stale.Capture(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := stale.List(context.Background(), Query{ID: strings.Repeat("1", 32)}); err == nil {
		t.Fatal("record older than 14 days should have been rotated away")
	}
}

func TestFailurePrivatePaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission checks")
	}
	assertRejectsWorldReadable(t)
	assertRejectsSymlinkHome(t)
	assertRequiresHome(t)
}

func assertRejectsWorldReadable(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	if _, err := Open(context.Background(), Options{Home: home}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(home, "failures"), 0o755); err != nil { //nolint:gosec // test fixtures a non-private directory
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), Options{Home: home}); err == nil || err.Error() != "failure: directory is not private" {
		t.Fatalf("err = %v", err)
	}
}

func assertRejectsSymlinkHome(t *testing.T) {
	t.Helper()
	linkHome := t.TempDir()
	target := filepath.Join(linkHome, "real")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(linkHome, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), Options{Home: link}); err == nil || err.Error() != "failure: directory is not private" {
		t.Fatalf("err = %v", err)
	}
}

func assertRequiresHome(t *testing.T) {
	t.Helper()
	if _, err := Open(context.Background(), Options{}); err == nil || err.Error() != "failure: home is empty" {
		t.Fatalf("err = %v", err)
	}
}

func TestListOlderThanContinuesNewestFirst(t *testing.T) {
	store := testStore(t, "dalgona", nil)
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	captured := []struct {
		id string
		at time.Time
	}{
		{strings.Repeat("1", 32), base},
		{strings.Repeat("a", 32), base.Add(time.Minute)},
		{strings.Repeat("b", 32), base.Add(time.Minute)},
		{strings.Repeat("c", 32), base.Add(2 * time.Minute)},
	}
	for _, entry := range captured {
		input := testInput()
		input.ID, input.Time = entry.id, entry.at
		if _, err := store.Capture(context.Background(), input); err != nil {
			t.Fatal(err)
		}
	}
	position := &Position{Time: base.Add(time.Minute), ID: strings.Repeat("b", 32)}
	records, err := store.List(context.Background(), Query{OlderThan: position})
	if err != nil {
		t.Fatal(err)
	}
	if got := recordIDs(records); !slices.Equal(got, []string{strings.Repeat("a", 32), strings.Repeat("1", 32)}) {
		t.Fatalf("older than b = %v", got)
	}
	records, err = store.List(context.Background(), Query{OlderThan: position, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := recordIDs(records); !slices.Equal(got, []string{strings.Repeat("a", 32)}) {
		t.Fatalf("one older than b = %v", got)
	}
}

func recordIDs(records []Record) []string {
	ids := make([]string, len(records))
	for i, record := range records {
		ids[i] = record.ID
	}
	return ids
}

func TestFailureWriteErrorHasNoRawFallback(t *testing.T) {
	var notice strings.Builder
	store := testStore(t, "dalgona", &notice)
	secret := "sk-ant-sekret9876543210ZYXW" //nolint:gosec // synthetic test-only secret
	input := testInput()
	input.Err = errors.New("leak " + secret)
	if err := os.RemoveAll(store.dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := store.Capture(context.Background(), input)
	if err == nil || !strings.HasPrefix(err.Error(), "failure: write local record:") {
		t.Fatalf("err = %v", err)
	}
	if got := notice.String(); got != "failure log unavailable; details were not written\n" {
		t.Fatalf("notice = %q", got)
	}
	if strings.Contains(notice.String(), secret) {
		t.Fatal("raw secret reached the notice")
	}
}

func TestFailureLocalCorrelationNeverPublished(t *testing.T) {
	store := testStore(t, "dalgona", nil)
	input := testInput()
	record, err := store.Capture(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	assertCorrelationUnpublished(t, store.dir, record)
	assertLocalCorrelation(t, store, record)
	assertLocalFailures(t, store, record)
}

func assertCorrelationUnpublished(t *testing.T, dir string, record Record) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "failure-"+record.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"sess-1", "turn-1", "call-1"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("correlation %q published in %s", secret, raw)
		}
	}
	if text := ReportText(record); strings.Contains(text, "sess-1") || strings.Contains(text, "turn-1") {
		t.Fatalf("correlation published in report text:\n%s", text)
	}
}

func assertLocalCorrelation(t *testing.T, store *Store, record Record) {
	t.Helper()
	local, err := store.Local(context.Background(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if local.Correlation.Session != "sess-1" || local.Correlation.CallID != "call-1" {
		t.Fatalf("local = %+v", local)
	}
	if local.RepairedArgsSHA256 == "" || local.OutputSHA256 == "" {
		t.Fatalf("local digests missing: %+v", local)
	}
}

func assertLocalFailures(t *testing.T, store *Store, record Record) {
	t.Helper()
	if _, err := store.Local(context.Background(), "ffffffffffffffffffffffffffffffff"); err == nil || err.Error() != ReasonMissingCorrelation {
		t.Fatalf("err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(store.dir, localFilename(record.ID)), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh, err := Open(context.Background(), Options{Home: filepath.Dir(store.dir), Product: "dalgona", Masker: mapMasker{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, localErr := fresh.Local(context.Background(), record.ID); localErr == nil || localErr.Error() != "failure case unavailable: local metadata is invalid" {
		t.Fatalf("err = %v", localErr)
	}
}
