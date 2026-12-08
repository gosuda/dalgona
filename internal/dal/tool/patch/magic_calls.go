package patch

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type writtenToolCall struct {
	name string
	args jsontext.Value
}

type normalizedArgs struct {
	startLine int
	endLine   int
	query     string
	replace   replaceInput
	repaired  jsontext.Value
}

var (
	magicPythonStartRE  = regexp.MustCompile(`^\s*(?:\[\s*)?(?:read|search|replace)\s*\(`)
	magicJSONStartRE    = regexp.MustCompile(`^\s*(?:\[\s*)?\{\s*"(?:name|function|arguments|parameters|read|search|replace)"`)
	magicFenceLineRE    = regexp.MustCompile("(?m)^[\\t ]*(`{3,}|~{3,})([^\\r\\n]*)\\r?$")
	magicToolFenceTagRE = regexp.MustCompile(`^tool_(?:code|response)$`)
	magicIntStringRE    = regexp.MustCompile(`^[+-]?\d+$`)
	magicPyIdentRE      = regexp.MustCompile(`^[A-Za-z_]\w*`)
	magicPyIntRE        = regexp.MustCompile(`^[+-]?(?:0[xX]_?[\da-fA-F](?:_?[\da-fA-F])*|0[oO]_?[0-7](?:_?[0-7])*|0[bB]_?[01](?:_?[01])*|\d(?:_?\d)*)`)
)

func isApplyToolName(name string) bool {
	return name == "read" || name == "search" || name == "replace"
}

func normalizeApplyArguments(name string, raw jsontext.Value) (normalizedArgs, bool, string) {
	object, err := decodeObject(raw)
	repaired := false
	if err != nil {
		recovered, ok := repeatedJSONObject(string(raw))
		if !ok {
			return normalizedArgs{}, false, fmt.Sprintf("Malformed %s arguments: %s\nSend one JSON object per call.", name, err.Error())
		}
		object = recovered
		repaired = true
	}
	var out normalizedArgs
	var msg string
	switch name {
	case "read":
		out, msg = normalizeReadObject(object)
	case "search":
		out, msg = normalizeSearchObject(object)
	case "replace":
		out, msg = normalizeReplaceObject(object)
	default:
		return normalizedArgs{}, false, "Available tools: replace, read, search."
	}
	if msg != "" {
		return normalizedArgs{}, false, msg
	}
	if repaired {
		out.repaired = canonicalObjectJSON(object)
	}
	return out, repaired, ""
}

func checkAllowedFields(object map[string]jsontext.Value, toolName string, allowed ...string) string {
	for key := range object {
		if !slices.Contains(allowed, key) {
			return fmt.Sprintf("unknown field %q for %s.", key, toolName)
		}
	}
	return ""
}

func normalizeReadObject(object map[string]jsontext.Value) (normalizedArgs, string) {
	if msg := checkAllowedFields(object, "read", "start_line", "end_line"); msg != "" {
		return normalizedArgs{}, msg
	}
	startLine, ok := positiveCoercedInt(object, "start_line")
	if !ok {
		return normalizedArgs{}, "start_line must be an integer >= 1."
	}
	endLine, ok := positiveCoercedInt(object, "end_line")
	if !ok {
		return normalizedArgs{}, "end_line must be an integer >= 1."
	}
	return normalizedArgs{startLine: startLine, endLine: endLine}, ""
}

func positiveCoercedInt(object map[string]jsontext.Value, name string) (int, bool) {
	n, ok, err := coerceIntField(object, name)
	return n, err == nil && ok && n >= 1
}

func normalizeSearchObject(object map[string]jsontext.Value) (normalizedArgs, string) {
	if msg := checkAllowedFields(object, "search", "query"); msg != "" {
		return normalizedArgs{}, msg
	}
	query, ok, err := optionalString(object, "query")
	if err != nil || !ok || query == "" {
		return normalizedArgs{}, "query must be a non-empty string."
	}
	return normalizedArgs{query: query}, ""
}

func normalizeReplaceObject(object map[string]jsontext.Value) (normalizedArgs, string) {
	if msg := checkAllowedFields(object, "replace", "old_string", "new_string", "replace_all"); msg != "" {
		return normalizedArgs{}, msg
	}
	newStr, hasNew, err := optionalString(object, "new_string")
	if err != nil {
		return normalizedArgs{}, "new_string must be a string."
	}
	if !hasNew {
		return normalizedArgs{}, "new_string is required; pass \"\" to delete."
	}
	oldStr, hasOld, err := optionalString(object, "old_string")
	if err != nil {
		return normalizedArgs{}, "old_string must be a string."
	}
	if !hasOld {
		return normalizedArgs{}, "old_string is required."
	}
	replaceAll, err := coerceBoolField(object, "replace_all")
	if err != nil {
		return normalizedArgs{}, "replace_all must be a boolean."
	}
	return normalizedArgs{replace: replaceInput{
		old: oldStr, newText: newStr, hasOld: true, hasNew: true, replaceAll: replaceAll,
	}}, ""
}

func coerceIntField(object map[string]jsontext.Value, name string) (int, bool, error) {
	val, ok := object[name]
	if !ok || bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
		return 0, false, nil
	}
	if str, err := jsonString(val); err == nil {
		if !magicIntStringRE.MatchString(str) {
			return 0, true, fmt.Errorf("expected integer")
		}
		n, err := strconv.Atoi(str)
		return n, true, err
	}
	return optionalInt(object, name)
}

func coerceBoolField(object map[string]jsontext.Value, name string) (bool, error) {
	val, ok := object[name]
	if !ok || bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
		return false, nil
	}
	if str, err := jsonString(val); err == nil {
		if str == "true" {
			return true, nil
		}
		if str == "false" {
			return false, nil
		}
		return false, fmt.Errorf("expected boolean")
	}
	return optionalBool(object, name)
}

func repeatedJSONObject(raw string) (map[string]jsontext.Value, bool) {
	firstRaw, ok := firstEqualJSONObject(raw)
	if !ok {
		return nil, false
	}
	obj, err := decodeObject(firstRaw)
	return obj, err == nil
}

func firstEqualJSONObject(raw string) (jsontext.Value, bool) {
	dec := jsontext.NewDecoder(strings.NewReader(raw))
	var firstRaw jsontext.Value
	var firstVal map[string]any
	count := 0
	for {
		val, err := dec.ReadValue()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false
		}
		var decoded map[string]any
		if json.Unmarshal(val, &decoded) != nil || decoded == nil {
			return nil, false
		}
		if count == 0 {
			firstRaw, firstVal = bytes.Clone(val), decoded
		} else if !reflect.DeepEqual(firstVal, decoded) {
			return nil, false
		}
		count++
	}
	return firstRaw, count >= 2
}

func canonicalObjectJSON(object map[string]jsontext.Value) jsontext.Value {
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf)
	_ = enc.WriteToken(jsontext.BeginObject)
	for _, k := range slices.Sorted(maps.Keys(object)) {
		_ = enc.WriteToken(jsontext.String(k))
		_ = enc.WriteValue(object[k])
	}
	_ = enc.WriteToken(jsontext.EndObject)
	return bytes.TrimSpace(buf.Bytes())
}

type fenceScanState struct {
	from        int
	inFence     bool
	fenceMarker string
	fenceTool   bool
	attempted   bool
	calls       []writtenToolCall
}

func parseWrittenToolCalls(text string) ([]writtenToolCall, bool) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	st := fenceScanState{}
	for _, loc := range magicFenceLineRE.FindAllStringSubmatchIndex(normalized, -1) {
		st.step(normalized, loc)
	}
	tail := normalized[st.from:]
	if st.inFence {
		st.attempted = st.attempted || st.fenceTool || magicPythonStartRE.MatchString(tail) || magicJSONStartRE.MatchString(tail)
	} else {
		st.attempted = parseBareLines(tail, &st.calls) || st.attempted
	}
	return st.calls, st.attempted
}

func (s *fenceScanState) step(normalized string, loc []int) {
	marker := normalized[loc[2]:loc[3]]
	tag := strings.TrimSpace(normalized[loc[4]:loc[5]])
	if !s.inFence {
		s.attempted = parseBareLines(normalized[s.from:loc[0]], &s.calls) || s.attempted
		s.fenceMarker = marker
		s.fenceTool = magicToolFenceTagRE.MatchString(tag)
		s.inFence = true
		s.from = min(len(normalized), loc[1]+1)
		return
	}
	if !strings.HasPrefix(marker, s.fenceMarker) || tag != "" {
		return
	}
	body := normalized[s.from:loc[0]]
	s.attempted = parseFenceBody(body, s.fenceTool, &s.calls) || s.attempted
	s.inFence = false
	s.from = min(len(normalized), loc[1]+1)
}

func parseBareLines(outside string, calls *[]writtenToolCall) bool {
	attempted := false
	for line := range strings.SplitSeq(outside, "\n") {
		if magicPythonStartRE.MatchString(line) {
			attempted = true
			if parsed, ok := newPythonCallsParser(line).parse(); ok {
				*calls = append(*calls, parsed...)
			}
		} else if magicJSONStartRE.MatchString(line) {
			attempted = true
		}
	}
	return attempted
}

func parseFenceBody(body string, toolTag bool, calls *[]writtenToolCall) bool {
	if magicPythonStartRE.MatchString(body) {
		if parsed, ok := newPythonCallsParser(body).parse(); ok {
			*calls = append(*calls, parsed...)
		}
		return true
	}
	attempted := toolTag || magicJSONStartRE.MatchString(body)
	val, ok := parseWrittenJSON(body)
	if !ok {
		return attempted
	}
	if list, isList := val.([]any); isList {
		for _, entry := range list {
			if call, ok := toWrittenToolCall(entry); ok {
				*calls = append(*calls, call)
			}
		}
		return attempted
	}
	if call, ok := toWrittenToolCall(val); ok {
		*calls = append(*calls, call)
	}
	return attempted
}

func parseWrittenJSON(text string) (any, bool) {
	var val any
	if err := json.Unmarshal([]byte(text), &val); err == nil {
		return val, true
	}
	replaced := replaceOutsideJSONStrings(text)
	if replaced == text {
		return nil, false
	}
	if err := json.Unmarshal([]byte(replaced), &val); err == nil {
		return val, true
	}
	return nil, false
}

func replaceOutsideJSONStrings(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] == '"' {
			end := scanJSONStringEnd(text, i)
			out.WriteString(text[i:end])
			i = end
			continue
		}
		if tok, lit, ok := matchPythonLiteralToken(text, i); ok {
			out.WriteString(lit)
			i += len(tok)
			continue
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

func scanJSONStringEnd(text string, start int) int {
	i := start + 1
	for i < len(text) {
		if text[i] == '\\' {
			i += 2
			continue
		}
		if text[i] == '"' {
			return i + 1
		}
		i++
	}
	return len(text)
}

func matchPythonLiteralToken(text string, i int) (string, string, bool) {
	if i > 0 && isIdentByte(text[i-1]) {
		return "", "", false
	}
	for _, pair := range [][2]string{{"True", "true"}, {"False", "false"}, {"None", "null"}} {
		kw, rep := pair[0], pair[1]
		if !strings.HasPrefix(text[i:], kw) {
			continue
		}
		end := i + len(kw)
		if end < len(text) && isIdentByte(text[end]) {
			continue
		}
		return kw, rep, true
	}
	return "", "", false
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func toWrittenToolCall(entry any) (writtenToolCall, bool) {
	m, ok := entry.(map[string]any)
	if !ok {
		return writtenToolCall{}, false
	}
	if fnMap, ok := m["function"].(map[string]any); ok {
		return toWrittenToolCall(fnMap)
	}
	toolName := firstStringField(m, "name", "function")
	if toolName == "" {
		return singleKeyWrittenCall(m)
	}
	if !isApplyToolName(toolName) {
		return writtenToolCall{}, false
	}
	params := extractWrittenParams(m)
	if params == nil {
		return writtenToolCall{}, false
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return writtenToolCall{}, false
	}
	return writtenToolCall{name: toolName, args: jsontext.Value(encoded)}, true
}

func firstStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			return s
		}
	}
	return ""
}

func singleKeyWrittenCall(m map[string]any) (writtenToolCall, bool) {
	if len(m) != 1 {
		return writtenToolCall{}, false
	}
	for only, rawParams := range m {
		if !isApplyToolName(only) {
			return writtenToolCall{}, false
		}
		params, ok := rawParams.(map[string]any)
		if !ok {
			return writtenToolCall{}, false
		}
		encoded, err := json.Marshal(params)
		if err != nil {
			return writtenToolCall{}, false
		}
		return writtenToolCall{name: only, args: jsontext.Value(encoded)}, true
	}
	return writtenToolCall{}, false
}

func extractWrittenParams(m map[string]any) map[string]any {
	for _, key := range []string{"parameters", "arguments"} {
		if raw, exists := m[key]; exists && raw != nil {
			return decodeParamMap(raw)
		}
	}
	rest := make(map[string]any, len(m))
	for k, v := range m {
		if k != "function" && k != "name" && k != "parameters" && k != "arguments" {
			rest[k] = v
		}
	}
	return rest
}

func decodeParamMap(raw any) map[string]any {
	if s, ok := raw.(string); ok {
		parsed, ok := parseWrittenJSON(s)
		if !ok {
			return nil
		}
		pm, _ := parsed.(map[string]any)
		return pm
	}
	pm, _ := raw.(map[string]any)
	return pm
}

type pythonCallsParser struct {
	text string
	at   int
}

func newPythonCallsParser(text string) *pythonCallsParser {
	return &pythonCallsParser{text: text}
}

func (p *pythonCallsParser) parse() ([]writtenToolCall, bool) {
	list := p.take("[")
	var calls []writtenToolCall
	for !list || !p.take("]") {
		call, ok := p.call()
		if !ok {
			return nil, false
		}
		calls = append(calls, call)
		if !list || p.take("]") {
			break
		}
		if !p.take(",") {
			return nil, false
		}
	}
	p.skipSpace()
	return calls, p.at == len(p.text)
}

func (p *pythonCallsParser) call() (writtenToolCall, bool) {
	name := p.matchRE(magicPyIdentRE)
	if !isApplyToolName(name) || !p.take("(") {
		return writtenToolCall{}, false
	}
	args := make(map[string]any)
	for !p.take(")") {
		if !p.parseKeywordArg(args) {
			return writtenToolCall{}, false
		}
		if p.take(")") {
			break
		}
		if !p.take(",") {
			return writtenToolCall{}, false
		}
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return writtenToolCall{}, false
	}
	return writtenToolCall{name: name, args: jsontext.Value(encoded)}, true
}

func (p *pythonCallsParser) parseKeywordArg(args map[string]any) bool {
	key := p.matchRE(magicPyIdentRE)
	if key == "" || !p.take("=") {
		return false
	}
	if _, dup := args[key]; dup {
		return false
	}
	val, ok := p.literal()
	if !ok {
		return false
	}
	args[key] = val
	return true
}

func (p *pythonCallsParser) literal() (any, bool) {
	p.skipSpace()
	if p.at >= len(p.text) {
		return nil, false
	}
	if ch := p.text[p.at]; ch == '"' || ch == '\'' {
		return p.pyString(ch)
	}
	if word := p.matchRE(magicPyIdentRE); word != "" {
		return pythonWordLiteral(word)
	}
	tok := p.matchRE(magicPyIntRE)
	if tok == "" {
		return nil, false
	}
	clean := strings.ReplaceAll(tok, "_", "")
	n, err := strconv.ParseInt(clean, 0, 64)
	if err != nil {
		return nil, false
	}
	return n, true
}

func pythonWordLiteral(word string) (any, bool) {
	switch word {
	case "True", "true":
		return true, true
	case "False", "false":
		return false, true
	case "None", "null":
		return nil, true
	default:
		return nil, false
	}
}

func (p *pythonCallsParser) pyString(quote byte) (string, bool) {
	delim := string(quote)
	triple := strings.Repeat(delim, 3)
	if strings.HasPrefix(p.text[p.at:], triple) {
		delim = triple
	}
	p.at += len(delim)
	var out strings.Builder
	for p.at < len(p.text) {
		if strings.HasPrefix(p.text[p.at:], delim) {
			p.at += len(delim)
			return out.String(), true
		}
		ch := p.text[p.at]
		if ch == '\\' {
			if !p.decodeEscape(&out) {
				return "", false
			}
			continue
		}
		if len(delim) == 1 && (ch == '\n' || ch == '\r') {
			return "", false
		}
		out.WriteByte(ch)
		p.at++
	}
	return "", false
}

var pySimpleEscapes = map[byte]byte{
	'a': '\a', 'b': '\b', 'f': '\f', 'n': '\n',
	'r': '\r', 't': '\t', 'v': '\v', '\'': '\'',
	'"': '"', '\\': '\\',
}

func (p *pythonCallsParser) decodeEscape(out *strings.Builder) bool {
	p.at++
	if p.at >= len(p.text) {
		return false
	}
	ch := p.text[p.at]
	if ch == '\n' {
		p.at++
		return true
	}
	if ch == '\r' && p.at+1 < len(p.text) && p.text[p.at+1] == '\n' {
		p.at += 2
		return true
	}
	if rep, ok := pySimpleEscapes[ch]; ok {
		out.WriteByte(rep)
		p.at++
		return true
	}
	return p.decodeComplexEscape(out, ch)
}

func (p *pythonCallsParser) decodeComplexEscape(out *strings.Builder, ch byte) bool {
	switch ch {
	case 'x':
		return p.decodeHexEscape(out, 2)
	case 'u':
		return p.decodeHexEscape(out, 4)
	case 'U':
		return p.decodeHexEscape(out, 8)
	case 'N':
		return false
	}
	if ch >= '0' && ch <= '7' {
		return p.decodeOctalEscape(out)
	}
	out.WriteByte('\\')
	out.WriteByte(ch)
	p.at++
	return true
}

func (p *pythonCallsParser) decodeHexEscape(out *strings.Builder, width int) bool {
	p.at++
	if p.at+width > len(p.text) {
		return false
	}
	code, err := strconv.ParseUint(p.text[p.at:p.at+width], 16, 32)
	if err != nil || code > utf8.MaxRune {
		return false
	}
	out.WriteRune(rune(code))
	p.at += width
	return true
}

func (p *pythonCallsParser) decodeOctalEscape(out *strings.Builder) bool {
	end := p.at
	for end < len(p.text) && end-p.at < 3 && p.text[end] >= '0' && p.text[end] <= '7' {
		end++
	}
	val, err := strconv.ParseUint(p.text[p.at:end], 8, 16)
	if err != nil {
		return false
	}
	out.WriteRune(rune(val))
	p.at = end
	return true
}

func (p *pythonCallsParser) skipSpace() {
	for p.at < len(p.text) {
		switch p.text[p.at] {
		case ' ', '\t', '\n', '\r', '\f', '\v':
			p.at++
		default:
			return
		}
	}
}

func (p *pythonCallsParser) take(token string) bool {
	p.skipSpace()
	if !strings.HasPrefix(p.text[p.at:], token) {
		return false
	}
	p.at += len(token)
	return true
}

func (p *pythonCallsParser) matchRE(re *regexp.Regexp) string {
	loc := re.FindStringIndex(p.text[p.at:])
	if loc == nil {
		return ""
	}
	s := p.text[p.at : p.at+loc[1]]
	p.at += loc[1]
	return s
}
