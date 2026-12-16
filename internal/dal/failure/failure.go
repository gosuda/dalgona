package failure

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/secrets"
)

type Class string

const (
	ClassPanic   Class = "panic"
	ClassTool    Class = "tool"
	ClassModel   Class = "model"
	ClassJournal Class = "journal"
	ClassRuntime Class = "runtime"
)

type Origin string

const (
	OriginMain   Origin = "main"
	OriginSide   Origin = "side"
	OriginDoctor Origin = "doctor"
	OriginTest   Origin = "test"
)

type Frame struct {
	Function string `json:"function"`
	File     string `json:"file"`
	Line     int    `json:"line"`
}

type Record struct {
	SchemaVersion int          `json:"schemaVersion"`
	ID            string       `json:"id"`
	Time          time.Time    `json:"time"`
	Product       string       `json:"product"`
	Version       string       `json:"version"`
	OS            string       `json:"os"`
	Arch          string       `json:"arch"`
	Class         Class        `json:"class"`
	Tool          string       `json:"tool"`
	Error         string       `json:"error"`
	Stack         []Frame      `json:"stack"`
	Args          string       `json:"args"`
	Output        string       `json:"output"`
	Fingerprint   string       `json:"fingerprint"`
	ContentFree   bool         `json:"contentFree"`
	Reportable    bool         `json:"reportable"`
	FailingStep   *FailureStep `json:"failingStep"`
}

type Input struct {
	ID          string
	Time        time.Time
	Product     string
	Version     string
	Class       Class
	Tool        string
	Err         error
	Frames      []Frame
	Args        string
	Output      string
	Workspace   string
	Origin      Origin
	Correlation Correlation
	FailingStep *FailureStep
}

type Masker interface {
	MaskWithError(string) (string, error)
}

const schemaVersion = 1

const (
	maxErrorBytes   = 4096
	maxArgsBytes    = 2048
	maxOutputBytes  = 4096
	maxStepArgs     = 8192
	maxStepJSON     = 16384
	maxRecordBytes  = 65536
	maxSidecarBytes = 4096
	maxRawField     = 1 << 20
	maxFrames       = 32
	keptFrames      = 16
	maxFuncBytes    = 256
	maxFileBytes    = 256
	maxRecords      = 256
	maxCommitted    = 8 << 20
	maxAge          = 14 * 24 * time.Hour
	stagingMaxAge   = 24 * time.Hour
)

const truncatedMarker = "[truncated]"

var (
	toolPattern    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	versionPattern = regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,80}$`)
	recordName     = regexp.MustCompile(`^failure-[0-9a-f]{32}\.json$`)
	idPattern      = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func NewID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("failure: random id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func validProduct(product string) bool {
	return product == "dal" || product == "dalgona"
}

func validClass(class Class) bool {
	switch class {
	case ClassPanic, ClassTool, ClassModel, ClassJournal, ClassRuntime:
		return true
	}
	return false
}

func validOrigin(origin Origin) bool {
	switch origin {
	case OriginMain, OriginSide, OriginDoctor, OriginTest:
		return true
	}
	return false
}

func normalizeTool(name string) string {
	if name == "" {
		return ""
	}
	if toolPattern.MatchString(name) {
		return name
	}
	return "unknown"
}

func normalizeVersion(version string) string {
	if version == "" {
		return "unknown"
	}
	if versionPattern.MatchString(version) {
		return version
	}
	return "unknown"
}

func Build(ctx context.Context, input Input, masker Masker) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if !validProduct(input.Product) || !validClass(input.Class) || !validOrigin(input.Origin) {
		return Record{}, errors.New("failure: invalid record")
	}
	id, err := resolveRecordID(input.ID)
	if err != nil {
		return Record{}, err
	}
	at := input.Time.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	version := normalizeVersion(input.Version)
	name := normalizeTool(input.Tool)
	masked, ok := maskRecordFields(input, masker)
	if !ok {
		return contentFree(contentFreeParams{product: input.Product, version: version, name: name, class: input.Class, id: id, at: at, origin: input.Origin}), nil
	}
	record := Record{
		SchemaVersion: schemaVersion,
		ID:            id,
		Time:          at,
		Product:       input.Product,
		Version:       version,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		Class:         input.Class,
		Tool:          name,
		Error:         truncateUTF8(redactSecrets(scrubPrivacy(masked.errText, input.Workspace, input.Product)), maxErrorBytes),
		Stack:         normalizeFrames(input.Frames),
		Args:          truncateUTF8(redactSecrets(scrubPrivacy(masked.args, input.Workspace, input.Product)), maxArgsBytes),
		Output:        truncateUTF8(redactSecrets(scrubPrivacy(masked.output, input.Workspace, input.Product)), maxOutputBytes),
		FailingStep:   maskFailingStep(input.FailingStep, masker),
	}
	record.Fingerprint = Fingerprint(record)
	record.Reportable = input.Product == "dalgona" && input.Origin == OriginMain
	return record, nil
}

func resolveRecordID(inputID string) (string, error) {
	if inputID == "" {
		generated, err := NewID()
		if err != nil {
			return "", err
		}
		return generated, nil
	}
	if !idPattern.MatchString(inputID) {
		return "", errors.New("failure: invalid record")
	}
	return inputID, nil
}

func maskRecordFields(input Input, masker Masker) (masked maskedRecordFields, ok bool) {
	message := ""
	if input.Err != nil {
		message = input.Err.Error()
	}
	if len(message) > maxRawField || len(input.Args) > maxRawField || len(input.Output) > maxRawField {
		return maskedRecordFields{}, false
	}
	if masker == nil {
		return maskedRecordFields{}, false
	}
	errText, err := masker.MaskWithError(message)
	if err != nil {
		return maskedRecordFields{}, false
	}
	argsText, err := maskArgs(masker, input.Tool, input.Args, input.Workspace)
	if err != nil {
		return maskedRecordFields{}, false
	}
	masked = maskedRecordFields{errText: errText, args: argsText}
	if !maskRecordOutput(input, masker, &masked) {
		return maskedRecordFields{}, false
	}
	return masked, true
}

type maskedRecordFields struct {
	errText string
	args    string
	output  string
}

func maskRecordOutput(input Input, masker Masker, masked *maskedRecordFields) bool {
	if !keepOutput(input.Tool) || input.Output == "" {
		return true
	}
	outText, err := masker.MaskWithError(input.Output)
	if err != nil {
		return false
	}
	masked.output = outText
	return true
}

type contentFreeParams struct {
	product string
	version string
	name    string
	class   Class
	id      string
	at      time.Time
	origin  Origin
}

func contentFree(params contentFreeParams) Record {
	record := Record{
		SchemaVersion: schemaVersion,
		ID:            params.id,
		Time:          params.at,
		Product:       params.product,
		Version:       params.version,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		Class:         params.class,
		Tool:          params.name,
		Error:         "failure details withheld: masking failed",
		ContentFree:   true,
		FailingStep: &FailureStep{
			SchemaVersion: schemaVersion,
			Status:        StatusUnavailable,
			Reason:        ReasonMaskingFailed,
		},
	}
	record.Fingerprint = Fingerprint(record)
	record.Reportable = params.product == "dalgona" && params.origin == OriginMain
	return record
}

func Fingerprint(record Record) string {
	fields := []string{"failure-v1", record.Product, string(record.Class), record.Tool}
	frames := normalizeFrames(record.Stack)
	if len(frames) == 0 {
		fields = append(fields, "no-stack")
	}
	for _, frame := range frames {
		fields = append(fields, frame.Function+"@"+frame.File)
	}
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(sum[:])
}

func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := max(limit-len(truncatedMarker), 0)
	for cut > 0 && !utf8.ValidString(s[:cut]) {
		cut--
	}
	return s[:cut] + truncatedMarker
}

type secretSpan struct {
	start int
	end   int
	match string
}

func redactSecrets(text string) string {
	if text == "" {
		return ""
	}
	spans := secretSpans(text)
	kept := mergeSecretSpans(spans, len(text))
	return applySecretSpans(text, kept)
}

func secretSpans(text string) []secretSpan {
	hits := secrets.Scan(text)
	spans := make([]secretSpan, 0, len(hits))
	for _, hit := range hits {
		if hit.Start < 0 || hit.End > len(text) || hit.Start >= hit.End {
			continue
		}
		spans = append(spans, secretSpan{start: hit.Start, end: hit.End, match: text[hit.Start:hit.End]})
	}
	slices.SortFunc(spans, func(a, b secretSpan) int {
		if a.end-a.start != b.end-b.start {
			return (b.end - b.start) - (a.end - a.start)
		}
		if a.match != b.match {
			return strings.Compare(a.match, b.match)
		}
		return a.start - b.start
	})
	return spans
}

func mergeSecretSpans(spans []secretSpan, length int) []secretSpan {
	var kept []secretSpan
	covered := make([]bool, length)
	for _, candidate := range spans {
		if spanOverlaps(covered, candidate) {
			continue
		}
		for i := candidate.start; i < candidate.end; i++ {
			covered[i] = true
		}
		kept = append(kept, candidate)
	}
	slices.SortFunc(kept, func(a, b secretSpan) int { return a.start - b.start })
	return kept
}

func spanOverlaps(covered []bool, candidate secretSpan) bool {
	for i := candidate.start; i < candidate.end; i++ {
		if covered[i] {
			return true
		}
	}
	return false
}

func applySecretSpans(text string, kept []secretSpan) string {
	var out strings.Builder
	out.Grow(len(text))
	pos := 0
	for _, done := range kept {
		out.WriteString(text[pos:done.start])
		out.WriteString("[redacted]")
		pos = done.end
	}
	out.WriteString(text[pos:])
	return out.String()
}

var (
	tokenPathPattern  = regexp.MustCompile(`(^|[\s"'` + "`" + `(=;|])((?:/[^\s"'` + "`" + `\\|&;()<>]*)|(?:~(?:/[^\s"'` + "`" + `]*)?))`)
	drivePathPattern  = regexp.MustCompile(`[A-Za-z]:[\\/][^ \t\n"'` + "`" + `]*`)
	uncPathPattern    = regexp.MustCompile(`\\\\[^\s"'` + "`" + `]+`)
	quotedPathPattern = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
	urlPattern        = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*:(?://|\\/\\/)(?:[^\s"'<>\\]|\\.)*`)
	envPattern        = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]{0,63}=[^\s"'` + "`" + `;&|]+`)
	emailPattern      = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+\b`)
)

func scrubPrivacy(text, workspace, product string) string {
	if text == "" {
		return ""
	}
	out := scrubWorkspacePaths(text, workspace)
	masked, urls := maskPrivacyURLs(out)
	masked = scrubEnvAssignments(masked)
	masked = emailPattern.ReplaceAllString(masked, "[redacted]")
	masked = scrubAbsolutePaths(masked)
	masked = scrubWorkspaceBase(masked, workspace, product)
	return restorePrivacyURLs(masked, urls)
}

func scrubWorkspacePaths(text, workspace string) string {
	if workspace == "" {
		return text
	}
	slashWorkspace := filepath.ToSlash(workspace)
	out := quotedPathPattern.ReplaceAllStringFunc(text, func(match string) string {
		return scrubQuotedMatch(match, slashWorkspace)
	})
	return replaceWorkspaceBare(out, slashWorkspace)
}

func scrubQuotedMatch(match, slashWorkspace string) string {
	inner := match[1 : len(match)-1]
	plain := strings.ReplaceAll(strings.ReplaceAll(inner, `\/`, "/"), `\\`, `\`)
	if rel, ok := workspaceRelative(plain, slashWorkspace); ok {
		return `"` + strings.ReplaceAll(rel, `\`, `\\`) + `"`
	}
	if isAbsolutePath(plain) {
		return `"[path]"`
	}
	return match
}

func maskPrivacyURLs(text string) (string, []string) {
	var urls []string
	masked := urlPattern.ReplaceAllStringFunc(text, func(match string) string {
		urls = append(urls, cleanURL(match))
		return "\x00" + strconv.Itoa(len(urls)-1) + "\x00"
	})
	return masked, urls
}

func scrubEnvAssignments(text string) string {
	return envPattern.ReplaceAllStringFunc(text, scrubEnvMatch)
}

func scrubEnvMatch(match string) string {
	name, value, _ := strings.Cut(match, "=")
	value = strings.TrimRight(value, ".,;:!?)")
	if value == "" {
		return match
	}
	return name + "=[redacted]"
}

func scrubAbsolutePaths(text string) string {
	out := tokenPathPattern.ReplaceAllString(text, "${1}[path]")
	out = drivePathPattern.ReplaceAllString(out, "[path]")
	return uncPathPattern.ReplaceAllString(out, "[path]")
}

func scrubWorkspaceBase(text, workspace, product string) string {
	if workspace == "" {
		return text
	}
	base := filepath.Base(filepath.ToSlash(workspace))
	if len(base) >= 3 && base != product && base != "." && base != "/" {
		return strings.ReplaceAll(text, base, "[path]")
	}
	return text
}

func restorePrivacyURLs(text string, urls []string) string {
	for i, cleaned := range urls {
		text = strings.ReplaceAll(text, "\x00"+strconv.Itoa(i)+"\x00", cleaned)
	}
	return text
}

func replaceWorkspaceBare(text, slashWorkspace string) string {
	var out strings.Builder
	rest := text
	for {
		index := strings.Index(rest, slashWorkspace)
		if index < 0 {
			out.WriteString(rest)
			return out.String()
		}
		rest = advanceBareSegment(&out, rest, index, slashWorkspace)
	}
}

func advanceBareSegment(out *strings.Builder, rest string, index int, slashWorkspace string) string {
	after := rest[index+len(slashWorkspace):]
	if after != "" && after[0] != '/' {
		out.WriteString(rest[:index+len(slashWorkspace)])
		return after
	}
	rel := bareRelText(after)
	if rel == "" {
		out.WriteString(rest[:index])
		out.WriteString("[path]")
		return after
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		out.WriteString(rest[:index])
		out.WriteString("[path]")
		return rest[index+len(slashWorkspace)+1+len(rel):]
	}
	out.WriteString(rest[:index])
	out.WriteString(rel)
	return rest[index+len(slashWorkspace)+1+len(rel):]
}

func bareRelText(after string) string {
	rel := strings.TrimPrefix(after, "/")
	end := len(rel)
	for i, c := range rel {
		if c == ' ' || c == '\t' || c == '\n' || c == '"' || c == '\'' || c == '`' {
			end = i
			break
		}
	}
	return rel[:end]
}

func workspaceRelative(path, slashWorkspace string) (string, bool) {
	plain := filepath.ToSlash(path)
	if plain == slashWorkspace {
		return ".", true
	}
	rel, err := filepath.Rel(slashWorkspace, plain)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

func isAbsolutePath(path string) bool {
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "~") {
		return true
	}
	if len(path) >= 3 && path[1] == ':' && (path[2] == '/' || path[2] == '\\') {
		return true
	}
	return false
}

func cleanURL(match string) string {
	before, after, ok := strings.Cut(match, ":")
	if !ok {
		return match
	}
	scheme := before
	rest := after
	rest = strings.ReplaceAll(rest, `\/`, "/")
	rest = strings.TrimPrefix(rest, "//")
	host := rest
	tail := ""
	for i, c := range rest {
		if c == '/' || c == '?' || c == '#' {
			host = rest[:i]
			tail = rest[i:]
			break
		}
	}
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	path := tail
	if cut := strings.IndexAny(path, "?#"); cut >= 0 {
		path = path[:cut]
	}
	if host == "" {
		return match
	}
	return scheme + "://" + host + path
}

func maskArgs(masker Masker, name, args, workspace string) (string, error) {
	if args == "" {
		return "", nil
	}
	var decoded any
	if err := json.Unmarshal([]byte(args), &decoded); err != nil {
		return maskRawArgs(masker, name, args)
	}
	projected, refusal := projectArgs(name, decoded, workspace)
	if refusal == ReasonPrivateContent || refusal == ReasonPreimage {
		return "", nil
	}
	if projected == nil {
		return masker.MaskWithError(args)
	}
	masked, err := maskDecoded(masker, projected)
	if err != nil {
		return "", err
	}
	encoded, encodeErr := json.Marshal(masked)
	if encodeErr != nil {
		return "", encodeErr
	}
	return masker.MaskWithError(string(encoded))
}

func maskRawArgs(masker Masker, name, args string) (string, error) {
	if name == "patch" || name == "rewrite" {
		return "", nil
	}
	return masker.MaskWithError(args)
}

func maskDecoded(masker Masker, value any) (any, error) {
	switch typed := value.(type) {
	case map[string]any:
		return maskDecodedMap(masker, typed)
	case []any:
		return maskDecodedSlice(masker, typed)
	case string:
		return masker.MaskWithError(typed)
	default:
		return value, nil
	}
}

func maskDecodedMap(masker Masker, typed map[string]any) (any, error) {
	out := make(map[string]any, len(typed))
	for key, item := range typed {
		maskedKey, keyErr := masker.MaskWithError(key)
		if keyErr != nil {
			return nil, keyErr
		}
		maskedItem, itemErr := maskDecoded(masker, item)
		if itemErr != nil {
			return nil, itemErr
		}
		out[maskedKey] = maskedItem
	}
	return out, nil
}

func maskDecodedSlice(masker Masker, typed []any) (any, error) {
	out := make([]any, 0, len(typed))
	for _, item := range typed {
		masked, err := maskDecoded(masker, item)
		if err != nil {
			return nil, err
		}
		out = append(out, masked)
	}
	return out, nil
}

func keepOutput(name string) bool {
	switch name {
	case "patch", "rewrite", "todo":
		return true
	}
	return false
}

func normalizeFrames(frames []Frame) []Frame {
	out := make([]Frame, 0, len(frames))
	for _, frame := range frames {
		function := frame.Function
		if index := strings.Index(function, "["); index >= 0 && strings.HasSuffix(function, "]") {
			function = function[:index]
		}
		if strings.HasPrefix(function, "runtime.") {
			continue
		}
		if strings.Contains(function, "internal/dal/failure.") {
			continue
		}
		out = append(out, Frame{
			Function: truncateUTF8(function, maxFuncBytes),
			File:     truncateUTF8(mapFailureFile(frame.File), maxFileBytes),
			Line:     frame.Line,
		})
		if len(out) >= keptFrames {
			break
		}
	}
	return out
}

const (
	modulePathPrefix = "github.com/gosuda/dalgona/"
	externalPrefix   = "[external]/"
	stdPrefix        = "std/"
)

var moduleDirs = [...]string{"internal/dal/", "internal/dalgona/", "llmstub/", "internal/commentgate/", "internal/driftgate/", "internal/pingate/", "internal/testdir/", "internal/uilanguage/", "cmd/", "assets/", "llm/"}

var moduleRoot = buildModuleRoot()

func buildModuleRoot() string {
	_, file, _, ok := runtime.Caller(0)
	root, found := strings.CutSuffix(file, "internal/dal/failure/failure.go")
	if !ok || !found || !isAbsolutePath(root) {
		return ""
	}
	return root
}

func mapFailureFile(path string) string {
	if path == "" || strings.HasPrefix(path, stdPrefix) || strings.HasPrefix(path, externalPrefix) {
		return path
	}
	if _, after, ok := strings.Cut(path, modulePathPrefix); ok {
		return after
	}
	if at := strings.Index(path, "@v"); at >= 0 && strings.Contains(path[at:], "/") {
		return externalFile(path)
	}
	if filepath.IsAbs(path) || isAbsolutePath(path) {
		return mapAbsoluteFile(path)
	}
	return mapRelativeFile(path)
}

func externalFile(path string) string {
	return externalPrefix + filepath.ToSlash(filepath.Base(path))
}

func mapAbsoluteFile(path string) string {
	if rel, inModule := strings.CutPrefix(path, moduleRoot); inModule && moduleRoot != "" {
		return rel
	}
	if goroot := runtime.GOROOT(); goroot != "" { //nolint:staticcheck // build-time GOROOT matches embedded stack paths
		if rel, err := filepath.Rel(filepath.Join(goroot, "src"), path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return stdPrefix + filepath.ToSlash(rel)
		}
	}
	return externalFile(path)
}

func mapRelativeFile(path string) string {
	for _, dir := range moduleDirs {
		if strings.HasPrefix(path, dir) {
			return path
		}
	}
	first, _, nested := strings.Cut(path, "/")
	if nested && !strings.Contains(first, ".") && (strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".s")) {
		return stdPrefix + path
	}
	return externalFile(path)
}

func CaptureFrames(skip int) []Frame {
	pcs := make([]uintptr, 64)
	count := runtime.Callers(skip+2, pcs)
	callers := runtime.CallersFrames(pcs[:count])
	var frames []Frame
	for {
		caller, more := callers.Next()
		frames = append(frames, Frame{Function: caller.Function, File: caller.File, Line: caller.Line})
		if !more {
			break
		}
	}
	return frames
}
