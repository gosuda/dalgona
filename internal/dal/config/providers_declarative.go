package config

import (
	"bytes"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

type tableFileDoc struct {
	fileDocBase
	Providers map[string]providerDoc `toml:"providers"`
}

type arrayFileDoc struct {
	fileDocBase
	Providers []declarativeProviderDoc `toml:"providers"`
}

var (
	providerIDRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	envVarNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	providerWires  = []string{WireChatCompletions, WireOpenAIResponses, WireAnthropicMessages}
	effortAllowset = []string{string(ReasoningLow), string(ReasoningMedium), string(ReasoningHigh), string(ReasoningXHigh), string(ReasoningMax)}
)

func canonicalProviderID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func decodeTOMLDocument(path string, raw []byte) (*fileDoc, error) {
	if err := rejectLegacySandboxKeys(path, raw); err != nil {
		return nil, err
	}
	if hasArrayProviders(raw) {
		var doc arrayFileDoc
		decoder := toml.NewDecoder(bytes.NewReader(raw)).DisallowUnknownFields().EnableUnmarshalerInterface()
		if err := decoder.Decode(&doc); err != nil {
			return nil, formatDecode(path, err)
		}
		return &fileDoc{fileDocBase: doc.fileDocBase, DeclarativeProviders: doc.Providers}, nil
	}
	var doc tableFileDoc
	decoder := toml.NewDecoder(bytes.NewReader(raw)).DisallowUnknownFields().EnableUnmarshalerInterface()
	if err := decoder.Decode(&doc); err != nil {
		return nil, formatDecode(path, err)
	}
	return &fileDoc{fileDocBase: doc.fileDocBase, Providers: doc.Providers}, nil
}

func hasArrayProviders(raw []byte) bool {
	var parser unstable.Parser
	parser.Reset(raw)
	for parser.NextExpression() {
		expression := parser.Expression()
		if expression.Kind == unstable.ArrayTable && firstKeyPart(expression) == "providers" {
			return true
		}
		if expression.Kind == unstable.KeyValue && firstKeyPart(expression) == "providers" && expression.Value().Kind == unstable.Array {
			return true
		}
	}
	return false
}

func firstKeyPart(node *unstable.Node) string {
	parts := node.Key()
	if parts.Next() {
		return string(parts.Node().Data)
	}
	return ""
}

func (c *Config) mergeProviders(current layer) error {
	seen := make(map[string]string, len(current.doc.Providers))
	for _, name := range slices.Sorted(maps.Keys(current.doc.Providers)) {
		canonical := canonicalProviderID(name)
		if prior, ok := seen[canonical]; ok {
			loc := lineMap(current.path, current.raw)["providers."+name]
			return fmt.Errorf("%s:%d: providers.%s duplicates providers.%s", loc.file, loc.line, name, prior)
		}
		seen[canonical] = name
		value := current.doc.Providers[name]
		c.Providers[canonical] = ProviderSpec{
			Wire:      strings.TrimSpace(value.Wire),
			BaseURL:   strings.TrimSpace(value.BaseURL),
			APIKeyEnv: strings.TrimSpace(value.APIKeyEnv),
		}
		c.mergeProviderModels(canonical, value.Models)
	}
	return c.mergeDeclarativeProviders(current)
}

func (c *Config) mergeDeclarativeProviders(current layer) error {
	if len(current.doc.DeclarativeProviders) == 0 {
		return nil
	}
	file := filepath.Base(current.path)
	blockLines := arrayProviderBlockLines(current.raw)
	seen := make(map[string]bool, len(current.doc.DeclarativeProviders))
	for index, entry := range current.doc.DeclarativeProviders {
		line := blockLineAt(blockLines, index)
		id, err := checkDeclarativeProvider(file, line, entry, seen)
		if err != nil {
			return err
		}
		seen[id] = true
		c.Providers[id] = ProviderSpec{
			Wire:      strings.TrimSpace(entry.Wire),
			BaseURL:   strings.TrimSpace(entry.BaseURL),
			APIKeyEnv: strings.TrimSpace(entry.APIKeyEnv),
		}
		c.mergeProviderModels(id, entry.Models)
	}
	return nil
}

func checkDeclarativeProvider(file string, line int, entry declarativeProviderDoc, seen map[string]bool) (string, error) {
	id := canonicalProviderID(entry.ID)
	if id == "" {
		return "", fmt.Errorf("%s:%d: [[providers]] entry requires a non-empty id", file, line)
	}
	if !providerIDRe.MatchString(id) {
		return "", fmt.Errorf("%s:%d: provider id %q must start with a letter or digit and use only letters, digits, ., _, or -", file, line, id)
	}
	if seen[id] {
		return "", fmt.Errorf("%s:%d: duplicate provider id %q", file, line, id)
	}
	if strings.TrimSpace(entry.BaseURL) == "" {
		return "", fmt.Errorf("%s:%d: providers.%s requires base_url", file, line, id)
	}
	return id, nil
}

func (c *Config) mergeProviderModels(providerID string, models map[string]modelDoc) {
	for _, modelName := range slices.Sorted(maps.Keys(models)) {
		c.mergeModelEntry(providerID+"/"+modelName, models[modelName])
	}
}

func arrayProviderBlockLines(raw []byte) []int {
	var lines []int
	var parser unstable.Parser
	parser.Reset(raw)
	for parser.NextExpression() {
		expression := parser.Expression()
		if expression.Kind == unstable.ArrayTable && tomlKey(expression) == "providers" {
			lines = append(lines, tomlKeyLine(raw, expression))
		}
	}
	return lines
}

func blockLineAt(lines []int, index int) int {
	if index >= 0 && index < len(lines) {
		return lines[index]
	}
	return 1
}

type providerLineRecord struct {
	suffix string
	line   int
}

type arrayProviderLineScanner struct {
	file    string
	raw     []byte
	out     map[string]origin
	inBlock bool
	subPath string
	blockID string
	records []providerLineRecord
}

func providerLineOrigins(path string, raw []byte) map[string]origin {
	if hasArrayProviders(raw) {
		out := map[string]origin{}
		scanner := arrayProviderLineScanner{file: filepath.Base(path), raw: raw, out: out}
		scanner.scan()
		return out
	}
	return tableProviderOrigins(filepath.Base(path), raw)
}

func tableProviderOrigins(file string, raw []byte) map[string]origin {
	out := map[string]origin{}
	var visit func([]string, *unstable.Node) []string
	visit = func(parts []string, expr *unstable.Node) []string {
		keys := expr.Key()
		for keys.Next() {
			parts = append(parts, string(keys.Node().Data))
		}
		if key := providerOriginKey(parts, expr.Kind); key != "" {
			out[key] = origin{file: file, line: tomlKeyLine(raw, expr)}
		}
		if expr.Kind == unstable.KeyValue && parts[0] == "providers" && expr.Value().Kind == unstable.InlineTable {
			children := expr.Value().Children()
			for children.Next() {
				visit(parts, children.Node())
			}
		}
		return parts
	}
	var parser unstable.Parser
	var section []string
	parser.Reset(raw)
	for parser.NextExpression() {
		expr := parser.Expression()
		if expr.Kind == unstable.KeyValue {
			visit(section, expr)
		} else {
			section = visit(section[:0], expr)
		}
	}
	return out
}

func providerOriginKey(parts []string, kind unstable.Kind) string {
	if len(parts) < 3 || parts[0] != "providers" {
		return ""
	}
	id := canonicalProviderID(parts[1])
	if len(parts) > 3 && parts[2] == "models" {
		return "models." + id + "/" + strings.Join(parts[3:], ".")
	}
	if len(parts) == 3 && kind == unstable.KeyValue {
		return providerFieldPrefix(id) + parts[2]
	}
	return ""
}

func providerFieldPrefix(id string) string {
	return "providers[" + id + "]."
}

func (s *arrayProviderLineScanner) scan() {
	var parser unstable.Parser
	parser.Reset(s.raw)
	for parser.NextExpression() {
		s.handleExpression(parser.Expression())
	}
	s.flush()
}

func (s *arrayProviderLineScanner) handleExpression(expression *unstable.Node) {
	if expression.Kind == unstable.ArrayTable {
		s.handleArrayTable(expression)
		return
	}
	if expression.Kind == unstable.Table {
		s.handleTable(expression)
		return
	}
	if expression.Kind == unstable.KeyValue {
		s.handleKeyValue(expression)
	}
}

func (s *arrayProviderLineScanner) handleArrayTable(expression *unstable.Node) {
	if tomlKey(expression) == "providers" {
		s.flush()
		s.inBlock = true
		s.subPath = ""
		s.records = append(s.records, providerLineRecord{suffix: "", line: tomlKeyLine(s.raw, expression)})
		return
	}
	s.flush()
	s.inBlock = false
}

func (s *arrayProviderLineScanner) handleTable(expression *unstable.Node) {
	key := tomlKey(expression)
	if s.inBlock && strings.HasPrefix(key, "providers.") {
		s.subPath = strings.TrimPrefix(key, "providers.")
		s.records = append(s.records, providerLineRecord{suffix: s.subPath, line: tomlKeyLine(s.raw, expression)})
		return
	}
	s.flush()
	s.inBlock = false
}

func (s *arrayProviderLineScanner) handleKeyValue(expression *unstable.Node) {
	if !s.inBlock {
		return
	}
	key := tomlKey(expression)
	if s.subPath == "" && key == "id" && expression.Value().Kind == unstable.String {
		s.blockID = canonicalProviderID(string(expression.Value().Data))
	}
	suffix := key
	if s.subPath != "" {
		suffix = s.subPath + "." + key
	}
	s.records = append(s.records, providerLineRecord{suffix: suffix, line: tomlKeyLine(s.raw, expression)})
}

func (s *arrayProviderLineScanner) flush() {
	if !s.inBlock || s.blockID == "" {
		s.blockID = ""
		s.records = nil
		return
	}
	for _, rec := range s.records {
		loc := origin{file: s.file, line: rec.line}
		if rec.suffix == "" {
			s.out["providers."+s.blockID] = loc
			continue
		}
		s.out[providerFieldPrefix(s.blockID)+rec.suffix] = loc
		if modelSuffix, ok := strings.CutPrefix(rec.suffix, "models."); ok && modelSuffix != "" {
			s.out["models."+s.blockID+"/"+modelSuffix] = loc
		}
	}
	s.blockID = ""
	s.records = nil
}

func (c *Config) validateProviders() []error {
	var errs []error
	for _, id := range slices.Sorted(maps.Keys(c.Providers)) {
		errs = append(errs, c.validateProvider(id, c.Providers[id])...)
	}
	return errs
}

func (c *Config) validateProvider(id string, spec ProviderSpec) []error {
	var errs []error
	prefix := "providers." + id
	field := providerFieldPrefix(id)
	if spec.Wire != "" && !one(spec.Wire, providerWires...) {
		errs = append(errs, c.valueError(field+"wire", prefix+".wire must be one of "+strings.Join(providerWires, ", ")))
	}
	if spec.BaseURL != "" && !validProviderURL(spec.BaseURL) {
		errs = append(errs, c.valueError(field+"base_url", prefix+".base_url must be an http or https URL with a host"))
	}
	if spec.APIKeyEnv != "" && !envVarNameRe.MatchString(spec.APIKeyEnv) {
		errs = append(errs, c.valueError(field+"api_key_env", prefix+".api_key_env must be a valid environment variable name"))
	}
	return errs
}

func validProviderURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func (c *Config) validateModelCapabilities() []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.Models)) {
		errs = append(errs, c.validateModelCapability(name, c.Models[name])...)
	}
	return errs
}

func (c *Config) validateModelCapability(name string, spec ModelSpec) []error {
	var errs []error
	table := "models." + name
	label := `[models."` + name + `"] `
	if spec.ContextWindow < 0 {
		errs = append(errs, c.valueError(table+".context_window", label+"context_window must not be negative"))
	}
	if spec.MaxOutput < 0 {
		errs = append(errs, c.valueError(table+".max_output", label+"max_output must not be negative"))
	}
	for _, effort := range spec.Efforts {
		if !one(effort, effortAllowset...) {
			errs = append(errs, c.valueError(table+".efforts", label+"efforts entries must be one of "+strings.Join(effortAllowset, ", ")))
			break
		}
	}
	return errs
}
