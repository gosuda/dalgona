package driftgate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	checkConfig   = "config-bijection"
	configSpecRel = "docs/dal/spec/config.md"
)

var topDocStructs = []string{"fileDoc", "tableFileDoc", "arrayFileDoc"}

type configSchema struct {
	topKeys    map[string][]string
	structKeys map[string]map[string]string
	embeds     map[string][]string
	allKeys    map[string]bool
}

type docKeyRef struct {
	line    int
	section string
	key     string
}

var (
	tableSectionHeading = regexp.MustCompile("`\\[([a-z][a-z0-9_]*)(?:\\.[^\\]]+)?\\]`")
	bracketDottedRef    = regexp.MustCompile("`\\[([a-z][a-z0-9_]*)\\]\\.([a-z][a-z0-9_]*)`")
	tomlSectionHeader   = regexp.MustCompile(`^\[+([a-z][a-z0-9_]*)(?:\.[^\]]+)?\]+$`)
	tomlKeyLine         = regexp.MustCompile(`^([a-z][a-z0-9_]*)\s*=`)
)

func CheckConfigBijection(root string) []Finding {
	docText, err := readRepoFile(root, configSpecRel)
	if err != nil {
		return []Finding{missingFileFinding(checkConfig, configSpecRel, err)}
	}
	schema, findings := loadConfigSchema(root)
	if len(findings) > 0 {
		return findings
	}
	refs := parseConfigDocKeys(docText)
	if len(refs) == 0 {
		return []Finding{{Check: checkConfig, File: configSpecRel, Symbol: "keys", Want: "documented keys", Got: "none"}}
	}
	var out []Finding
	for _, ref := range refs {
		if !schema.allows(ref) {
			out = append(out, Finding{
				Check:  checkConfig,
				File:   configSpecRel,
				Line:   ref.line,
				Symbol: ref.label(),
				Want:   "matching toml tag in internal/dal/config or internal/dalgona/config",
				Got:    "undocumented in Go TOML schema",
			})
		}
	}
	sortFindings(out)
	return out
}

func (r docKeyRef) label() string {
	if r.section == "" {
		return r.key
	}
	return r.section + "." + r.key
}

func (s configSchema) allows(ref docKeyRef) bool {
	if strings.Contains(ref.key, ".") {
		sec, field, _ := strings.Cut(ref.key, ".")
		return s.allows(docKeyRef{section: sec, key: field})
	}
	if ref.section == "" {
		_, ok := s.topKeys[ref.key]
		return ok
	}
	structNames, ok := s.topKeys[ref.section]
	if !ok {
		return false
	}
	if ref.key == "" {
		return true
	}
	return s.anyStructHasKey(structNames, ref.key)
}

func (s configSchema) anyStructHasKey(structNames []string, key string) bool {
	for _, name := range structNames {
		if _, exists := s.structKeys[name][key]; exists {
			return true
		}
	}
	return false
}

func loadConfigSchema(root string) (configSchema, []Finding) {
	schema := configSchema{
		topKeys:    map[string][]string{},
		structKeys: map[string]map[string]string{},
		embeds:     map[string][]string{},
		allKeys:    map[string]bool{},
	}
	dirs := []string{"internal/dal/config", "internal/dalgona/config"}
	parsedAny := false
	for _, relDir := range dirs {
		dirPath := filepath.Join(root, filepath.FromSlash(relDir))
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			if os.IsNotExist(err) && relDir == "internal/dalgona/config" {
				continue
			}
			return schema, []Finding{missingFileFinding(checkConfig, relDir, err)}
		}
		if err := parseConfigDir(dirPath, entries, &schema); err != nil {
			return schema, []Finding{missingFileFinding(checkConfig, relDir, err)}
		}
		parsedAny = true
	}
	schema.finalize()
	if !parsedAny || len(schema.allKeys) == 0 {
		return schema, []Finding{{Check: checkConfig, File: "internal/dal/config", Symbol: "toml", Want: "struct toml tags", Got: "none"}}
	}
	return schema, nil
}

func (s *configSchema) ensureStruct(name string) map[string]string {
	fields := s.structKeys[name]
	if fields == nil {
		fields = map[string]string{}
		s.structKeys[name] = fields
	}
	return fields
}

func (s *configSchema) finalize() {
	for name := range s.structKeys {
		s.flattenStruct(name, map[string]bool{})
	}
	for _, rootName := range topDocStructs {
		for tagName, elemType := range s.structKeys[rootName] {
			s.addTopKey(tagName, elemType)
		}
	}
}

func (s *configSchema) flattenStruct(name string, visiting map[string]bool) {
	if visiting[name] {
		return
	}
	visiting[name] = true
	defer delete(visiting, name)
	dst := s.ensureStruct(name)
	for _, embedded := range s.embeds[name] {
		s.flattenStruct(embedded, visiting)
		for tagName, elemType := range s.structKeys[embedded] {
			if _, exists := dst[tagName]; !exists {
				dst[tagName] = elemType
			}
		}
	}
}

func (s *configSchema) addTopKey(tagName, elemType string) {
	cur := s.topKeys[tagName]
	if elemType != "" && !slices.Contains(cur, elemType) {
		cur = append(cur, elemType)
	}
	s.topKeys[tagName] = cur
}

func parseConfigDir(dir string, entries []os.DirEntry, schema *configSchema) error {
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return err
		}
		collectStructTOMLTags(file, schema)
	}
	return nil
}

func collectStructTOMLTags(file *ast.File, schema *configSchema) {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			collectStructFields(ts.Name.Name, st, schema)
		}
	}
}

func collectStructFields(typeName string, st *ast.StructType, schema *configSchema) {
	fields := schema.ensureStruct(typeName)
	for _, field := range st.Fields.List {
		tagName := parseTOMLTag(field.Tag)
		if tagName == "-" {
			continue
		}
		if len(field.Names) == 0 && tagName == "" {
			if embedded := fieldElementTypeName(field.Type); embedded != "" {
				schema.embeds[typeName] = append(schema.embeds[typeName], embedded)
			}
			continue
		}
		if tagName == "" {
			continue
		}
		fields[tagName] = fieldElementTypeName(field.Type)
		schema.allKeys[tagName] = true
	}
}

func parseTOMLTag(lit *ast.BasicLit) string {
	if lit == nil {
		return ""
	}
	unquoted, err := strconv.Unquote(lit.Value)
	if err != nil {
		return ""
	}
	raw := reflect.StructTag(unquoted).Get("toml")
	name, _, _ := strings.Cut(raw, ",")
	return strings.TrimSpace(name)
}

func fieldElementTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return fieldElementTypeName(t.X)
	case *ast.ArrayType:
		return fieldElementTypeName(t.Elt)
	case *ast.MapType:
		return fieldElementTypeName(t.Value)
	default:
		return ""
	}
}

func parseConfigDocKeys(text string) []docKeyRef {
	lines := strings.Split(text, "\n")
	var refs []docKeyRef
	tableSection := ""
	inTOMLFence := false
	fenceSection := ""
	inKeyTable := false
	for i, raw := range lines {
		lineNo := i + 1
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") {
			inTOMLFence, fenceSection = stepTOMLFence(trimmed, inTOMLFence)
			inKeyTable, tableSection = false, ""
			continue
		}
		if inTOMLFence {
			fenceSection, refs = parseTOMLFenceLine(lineNo, trimmed, fenceSection, refs)
			continue
		}
		if strings.HasPrefix(trimmed, "|") {
			inKeyTable, refs = parseConfigTableLine(lineNo, trimmed, tableSection, inKeyTable, refs)
			continue
		}
		if trimmed == "" {
			inKeyTable = false
			continue
		}
		inKeyTable = false
		tableSection, refs = parseConfigProseLine(lineNo, trimmed, refs)
	}
	return refs
}

func stepTOMLFence(trimmed string, inFence bool) (bool, string) {
	if inFence {
		return false, ""
	}
	lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
	return lang == "toml", ""
}

func parseTOMLFenceLine(lineNo int, trimmed, section string, refs []docKeyRef) (string, []docKeyRef) {
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return section, refs
	}
	if m := tomlSectionHeader.FindStringSubmatch(trimmed); m != nil {
		refs = append(refs, docKeyRef{line: lineNo, section: m[1]})
		return m[1], refs
	}
	if m := tomlKeyLine.FindStringSubmatch(trimmed); m != nil {
		refs = append(refs, docKeyRef{line: lineNo, section: section, key: m[1]})
	}
	return section, refs
}

func parseConfigTableLine(lineNo int, trimmed, section string, inKeyTable bool, refs []docKeyRef) (bool, []docKeyRef) {
	cells := tableCells(trimmed)
	if len(cells) < 2 || isSeparatorRow(cells) {
		return inKeyTable, refs
	}
	if cells[0] == "Key" {
		return true, refs
	}
	if !inKeyTable {
		return false, refs
	}
	key := stripBackticks(cells[0])
	if key == "" {
		return true, refs
	}
	if strings.Contains(key, ".") {
		refs = append(refs, docKeyRef{line: lineNo, key: key})
		return true, refs
	}
	refs = append(refs, docKeyRef{line: lineNo, section: section, key: key})
	return true, refs
}

func parseConfigProseLine(lineNo int, trimmed string, refs []docKeyRef) (string, []docKeyRef) {
	if strings.HasPrefix(trimmed, "## ") || strings.Contains(trimmed, "not valid configuration keys") {
		return "", refs
	}
	if m := bracketDottedRef.FindStringSubmatch(trimmed); m != nil {
		refs = append(refs, docKeyRef{line: lineNo, section: m[1], key: m[2]})
	}
	if m := tableSectionHeading.FindStringSubmatch(trimmed); m != nil {
		refs = append(refs, docKeyRef{line: lineNo, section: m[1]})
		return m[1], refs
	}
	return "", refs
}
