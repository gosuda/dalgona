package devin

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
)

func isGeminiModel(modelID, chatModelUID string) bool {
	return strings.Contains(strings.ToLower(modelID), "gemini") ||
		strings.Contains(strings.ToLower(chatModelUID), "gemini")
}

type schemaEntry struct {
	key string
	val any
}

type schemaObject struct {
	entries []schemaEntry
}

func (o *schemaObject) get(key string) (any, bool) {
	for _, e := range o.entries {
		if e.key == key {
			return e.val, true
		}
	}
	return nil, false
}

func (o *schemaObject) set(key string, val any) {
	for i := range o.entries {
		if o.entries[i].key == key {
			o.entries[i].val = val
			return
		}
	}
	o.entries = append(o.entries, schemaEntry{key: key, val: val})
}

func (o *schemaObject) delete(key string) {
	for i := range o.entries {
		if o.entries[i].key == key {
			o.entries = slices.Delete(o.entries, i, i+1)
			return
		}
	}
}

func (o *schemaObject) clone() *schemaObject {
	copied := make([]schemaEntry, len(o.entries))
	copy(copied, o.entries)
	return &schemaObject{entries: copied}
}

var googleSnakeRenames = map[string]string{
	"additional_properties": "additionalProperties",
	"any_of":                "anyOf",
	"prefix_items":          "prefixItems",
	"property_ordering":     "propertyOrdering",
}

var googleUnsupportedFields = map[string]bool{
	"$schema": true, "$id": true, "$anchor": true, "$ref": true, "$defs": true,
	"$dynamicRef": true, "$dynamicAnchor": true, "examples": true, "prefixItems": true,
	"unevaluatedProperties": true, "unevaluatedItems": true, "patternProperties": true,
	"additionalProperties": true, "propertyNames": true, "minItems": true, "maxItems": true,
	"uniqueItems": true, "contains": true, "minContains": true, "maxContains": true,
	"additionalItems": true, "minLength": true, "maxLength": true, "minimum": true,
	"maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true, "multipleOf": true,
	"pattern": true, "format": true, "contentEncoding": true, "contentMediaType": true,
	"contentSchema": true, "dependencies": true, "dependentSchemas": true,
	"dependentRequired": true, "x-mcp-header": true, "x-omp-path": true,
	"deprecated": true, "readOnly": true, "writeOnly": true, "$comment": true,
}

var googleLiftableFields = map[string]bool{
	"pattern": true, "format": true, "minLength": true, "maxLength": true,
	"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true,
	"multipleOf": true, "minItems": true, "maxItems": true, "uniqueItems": true,
	"minProperties": true, "maxProperties": true, "default": true, "examples": true,
}

var subschemaValueKeys = map[string]bool{
	"items": true, "additionalItems": true, "unevaluatedItems": true, "not": true,
	"if": true, "then": true, "else": true, "contains": true,
	"propertyNames": true, "contentSchema": true,
}

var subschemaArrayKeys = map[string]bool{
	"anyOf": true, "oneOf": true, "allOf": true, "prefixItems": true,
}

var subschemaMapKeys = map[string]bool{
	"properties": true, "patternProperties": true, "dependencies": true,
	"dependentSchemas": true, "$defs": true, "definitions": true,
}

var typeSpecificKeys = map[string]map[string]bool{
	"array":   {"items": true, "prefixItems": true, "contains": true, "minContains": true, "maxContains": true, "minItems": true, "maxItems": true, "uniqueItems": true, "unevaluatedItems": true},
	"object":  {"properties": true, "required": true, "additionalProperties": true, "patternProperties": true, "propertyNames": true, "minProperties": true, "maxProperties": true, "dependentRequired": true, "dependentSchemas": true, "unevaluatedProperties": true},
	"string":  {"minLength": true, "maxLength": true, "pattern": true, "format": true, "contentEncoding": true, "contentMediaType": true},
	"number":  {"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true, "multipleOf": true},
	"integer": {"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true, "multipleOf": true},
}

func isAnyTypeSpecificKey(key string) bool {
	for _, keys := range typeSpecificKeys {
		if keys[key] {
			return true
		}
	}
	return false
}

func normalizeSchemaForGoogle(raw []byte) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	root, err := decodeSchemaValue(dec)
	if err != nil {
		return nil, fmt.Errorf("devin: decode tool schema: %w", err)
	}
	if err := model.RequireJSONEOF(dec); err != nil {
		return nil, fmt.Errorf("devin: tool schema trailing data: %w", err)
	}
	resolved := derefSchema(root, root, make(map[string]bool))
	normalized := normalizeGoogleNode(resolved, false, true)
	var out bytes.Buffer
	enc := model.NewJSONEncoder(&out)
	encodeSchemaValue(enc, normalized)
	if err := enc.Err(); err != nil {
		return nil, fmt.Errorf("devin: encode google schema: %w", err)
	}
	return out.Bytes(), nil
}

func decodeSchemaValue(dec *jsontext.Decoder) (any, error) {
	switch dec.PeekKind() {
	case '{':
		return decodeSchemaObject(dec)
	case '[':
		return decodeSchemaArray(dec)
	case '"':
		return model.ReadString(dec)
	case 't', 'f':
		return model.ReadBool(dec)
	case 'n':
		return nil, dec.SkipValue()
	case '0':
		return decodeSchemaNumber(dec)
	case jsontext.KindInvalid, jsontext.KindEndObject, jsontext.KindEndArray:
		return nil, errors.New("unexpected JSON token")
	default:
		return nil, errors.New("unexpected JSON token")
	}
}

func decodeSchemaNumber(dec *jsontext.Decoder) (jsonNumber, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return "", err
	}
	return jsonNumber(tok.String()), nil
}

type jsonNumber string

func decodeSchemaObject(dec *jsontext.Decoder) (*schemaObject, error) {
	obj := &schemaObject{}
	err := model.ReadObjectFields(dec, func(key string) error {
		val, err := decodeSchemaValue(dec)
		if err != nil {
			return err
		}
		obj.set(key, val)
		return nil
	})
	return obj, err
}

func decodeSchemaArray(dec *jsontext.Decoder) ([]any, error) {
	var items []any
	err := model.ReadArrayItems(dec, func(int) error {
		val, err := decodeSchemaValue(dec)
		if err != nil {
			return err
		}
		items = append(items, val)
		return nil
	})
	return items, err
}

func encodeSchemaValue(enc *model.JSONEncoder, value any) {
	switch v := value.(type) {
	case nil:
		enc.Null()
	case bool:
		enc.Bool(v)
	case string:
		enc.String(v)
	case jsonNumber:
		enc.Value(jsontext.Value(v))
	case []any:
		encodeSchemaArray(enc, v)
	case *schemaObject:
		encodeSchemaObj(enc, v)
	}
}

func encodeSchemaArray(enc *model.JSONEncoder, items []any) {
	enc.BeginArray()
	for _, item := range items {
		encodeSchemaValue(enc, item)
	}
	enc.EndArray()
}

func encodeSchemaObj(enc *model.JSONEncoder, obj *schemaObject) {
	enc.BeginObject()
	for _, entry := range obj.entries {
		enc.Key(entry.key)
		encodeSchemaValue(enc, entry.val)
	}
	enc.EndObject()
}

func derefSchema(node, root any, active map[string]bool) any {
	switch v := node.(type) {
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = derefSchema(item, root, active)
		}
		return out
	case *schemaObject:
		return derefObject(v, root, active)
	default:
		return node
	}
}

func derefObject(obj *schemaObject, root any, active map[string]bool) any {
	if rawRef, ok := obj.get("$ref"); ok {
		if ref, isStr := rawRef.(string); isStr {
			if target, found := resolveRef(root, ref, active); found {
				return mergeRefSiblings(target, obj, root, active)
			}
		}
	}
	out := &schemaObject{entries: make([]schemaEntry, 0, len(obj.entries))}
	for _, e := range obj.entries {
		if e.key == "$defs" || e.key == "definitions" {
			continue
		}
		out.entries = append(out.entries, schemaEntry{key: e.key, val: derefSchema(e.val, root, active)})
	}
	return out
}

func resolveRef(root any, ref string, active map[string]bool) (any, bool) {
	if !strings.HasPrefix(ref, "#/") || active[ref] {
		return nil, false
	}
	current := root
	for segment := range strings.SplitSeq(ref[2:], "/") {
		part := strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
		obj, ok := current.(*schemaObject)
		if !ok {
			return nil, false
		}
		next, found := obj.get(part)
		if !found {
			return nil, false
		}
		current = next
	}
	active[ref] = true
	resolved := derefSchema(current, root, active)
	delete(active, ref)
	return resolved, true
}

func mergeRefSiblings(target any, origin *schemaObject, root any, active map[string]bool) any {
	targetObj, ok := target.(*schemaObject)
	if !ok {
		return target
	}
	merged := targetObj.clone()
	for _, e := range origin.entries {
		if e.key == "$ref" || e.key == "$defs" || e.key == "definitions" {
			continue
		}
		merged.set(e.key, derefSchema(e.val, root, active))
	}
	return merged
}

func normalizeGoogleNode(value any, insideMap, boolSubschema bool) any {
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = normalizeGoogleNode(item, false, boolSubschema)
		}
		return out
	case bool:
		return coerceBoolSubschema(v, boolSubschema)
	case *schemaObject:
		return normalizeGoogleObject(v, insideMap, boolSubschema)
	default:
		return value
	}
}

func coerceBoolSubschema(val, boolSubschema bool) any {
	if !boolSubschema {
		return val
	}
	if val {
		return &schemaObject{}
	}
	return &schemaObject{entries: []schemaEntry{{key: "not", val: &schemaObject{}}}}
}

func normalizeGoogleObject(obj *schemaObject, insideMap, boolSubschema bool) *schemaObject {
	if insideMap {
		return normalizeSchemaMap(obj)
	}
	cur := applySnakeRenames(obj)
	cur = splitTypeArrayIntoAnyOf(cur)
	cur = collapseNullFields(cur)
	if collapsed, ok := collapseConstCombiner(cur, boolSubschema); ok {
		return collapsed
	}
	return normalizeKeywords(cur, boolSubschema)
}

func normalizeSchemaMap(obj *schemaObject) *schemaObject {
	out := &schemaObject{entries: make([]schemaEntry, 0, len(obj.entries))}
	for _, e := range obj.entries {
		out.entries = append(out.entries, schemaEntry{
			key: e.key,
			val: normalizeGoogleNode(e.val, false, true),
		})
	}
	return out
}

func applySnakeRenames(obj *schemaObject) *schemaObject {
	out := &schemaObject{entries: make([]schemaEntry, 0, len(obj.entries))}
	for _, e := range obj.entries {
		if renamed, ok := googleSnakeRenames[e.key]; ok {
			out.set(renamed, e.val)
			continue
		}
		if _, exists := out.get(e.key); !exists {
			out.set(e.key, e.val)
		}
	}
	return out
}

func splitTypeArrayIntoAnyOf(obj *schemaObject) *schemaObject {
	rawType, hasType := obj.get("type")
	if !hasType {
		return obj
	}
	typeArr, isArr := rawType.([]any)
	if !isArr {
		return obj
	}
	if existing, hasAnyOf := obj.get("anyOf"); hasAnyOf {
		if _, ok := existing.([]any); ok {
			return obj
		}
	}
	nonNull, sawNull := collectTypeStrings(typeArr)
	if len(nonNull) < 2 {
		return obj
	}
	return buildTypeSplitObject(obj, nonNull, sawNull)
}

func collectTypeStrings(items []any) ([]string, bool) {
	var nonNull []string
	sawNull := false
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			continue
		}
		if s == "null" {
			sawNull = true
			continue
		}
		if !slices.Contains(nonNull, s) {
			nonNull = append(nonNull, s)
		}
	}
	return nonNull, sawNull
}

func buildTypeSplitObject(obj *schemaObject, types []string, sawNull bool) *schemaObject {
	branches := make([]*schemaObject, len(types))
	for i, typ := range types {
		branches[i] = &schemaObject{entries: []schemaEntry{{key: "type", val: typ}}}
	}
	out := &schemaObject{}
	for _, e := range obj.entries {
		if e.key == "type" {
			continue
		}
		if !isAnyTypeSpecificKey(e.key) {
			out.set(e.key, e.val)
			continue
		}
		assignTypeSpecificBranch(branches, types, e)
	}
	if sawNull {
		out.set("nullable", true)
	}
	anyBranches := make([]any, len(branches))
	for i, b := range branches {
		anyBranches[i] = b
	}
	out.set("anyOf", anyBranches)
	return out
}

func assignTypeSpecificBranch(branches []*schemaObject, types []string, entry schemaEntry) {
	for i, typ := range types {
		if typeSpecificKeys[typ][entry.key] {
			branches[i].set(entry.key, entry.val)
		}
	}
}

func collapseNullFields(obj *schemaObject) *schemaObject {
	if rawType, ok := obj.get("type"); ok && rawType == "null" {
		out := obj.clone()
		out.delete("type")
		out.set("nullable", true)
		return out
	}
	rawAnyOf, ok := obj.get("anyOf")
	if !ok {
		return obj
	}
	variants, ok := rawAnyOf.([]any)
	if !ok {
		return obj
	}
	kept, sawNull := filterNullVariants(variants)
	if !sawNull {
		return obj
	}
	return applyCollapsedNullVariants(obj, kept)
}

func filterNullVariants(variants []any) ([]any, bool) {
	var kept []any
	sawNull := false
	for _, v := range variants {
		if sub, ok := v.(*schemaObject); ok {
			if t, has := sub.get("type"); has && t == "null" {
				sawNull = true
				continue
			}
		}
		kept = append(kept, v)
	}
	return kept, sawNull
}

func applyCollapsedNullVariants(obj *schemaObject, kept []any) *schemaObject {
	out := obj.clone()
	out.set("nullable", true)
	if len(kept) == 0 {
		out.delete("anyOf")
		return out
	}
	if len(kept) == 1 {
		if sole, ok := kept[0].(*schemaObject); ok {
			out.delete("anyOf")
			for _, e := range sole.entries {
				if _, exists := out.get(e.key); !exists {
					out.set(e.key, e.val)
				}
			}
			return out
		}
	}
	out.set("anyOf", kept)
	return out
}

func collapseConstCombiner(obj *schemaObject, boolSubschema bool) (*schemaObject, bool) {
	for _, combiner := range []string{"anyOf", "oneOf"} {
		raw, ok := obj.get(combiner)
		if !ok {
			continue
		}
		variants, ok := raw.([]any)
		if !ok || len(variants) == 0 {
			continue
		}
		if !allVariantsHaveConst(variants) {
			continue
		}
		return buildConstCombinerResult(obj, combiner, variants, boolSubschema), true
	}
	return nil, false
}

func allVariantsHaveConst(variants []any) bool {
	for _, v := range variants {
		sub, ok := v.(*schemaObject)
		if !ok {
			return false
		}
		if _, hasConst := sub.get("const"); !hasConst {
			return false
		}
	}
	return true
}

func buildConstCombinerResult(obj *schemaObject, combiner string, variants []any, boolSubschema bool) *schemaObject {
	result := &schemaObject{}
	var enumVals []any
	for _, v := range variants {
		c, _ := v.(*schemaObject).get("const")
		enumVals = appendUniqueValue(enumVals, c)
	}
	result.set("enum", enumVals)
	inferCombinerType(result, variants, enumVals)
	var spill []schemaEntry
	for _, e := range obj.entries {
		if e.key == combiner {
			continue
		}
		if _, exists := result.get(e.key); exists {
			continue
		}
		spill = copyGoogleKeyword(result, e.key, e.val, spill)
	}
	applyDescriptionSpill(result, spill)
	return finalizeGoogleNode(result, boolSubschema)
}

func inferCombinerType(result *schemaObject, variants, enumVals []any) {
	if explicit, ok := uniformExplicitType(variants); ok {
		result.set("type", explicit)
		return
	}
	nonNull, sawNull := inferEnumTypes(enumVals)
	if len(nonNull) == 1 {
		result.set("type", nonNull[0])
		if sawNull {
			result.set("nullable", true)
		}
	}
}

func uniformExplicitType(variants []any) (string, bool) {
	var first string
	for _, v := range variants {
		raw, ok := v.(*schemaObject).get("type")
		typ, isStr := raw.(string)
		if !ok || !isStr || typ == "" {
			return "", false
		}
		if first == "" {
			first = typ
		} else if typ != first {
			return "", false
		}
	}
	return first, first != ""
}

func inferEnumTypes(values []any) ([]string, bool) {
	var nonNull []string
	sawNull := false
	for _, v := range values {
		typ := inferJSONType(v)
		if typ == "" {
			continue
		}
		if typ == "null" {
			sawNull = true
			continue
		}
		if !slices.Contains(nonNull, typ) {
			nonNull = append(nonNull, typ)
		}
	}
	return nonNull, sawNull
}

func normalizeKeywords(obj *schemaObject, boolSubschema bool) *schemaObject {
	result := &schemaObject{}
	var spill []schemaEntry
	var constVal any
	hasConst := false
	for _, e := range obj.entries {
		if e.key == "const" {
			constVal, hasConst = e.val, true
			continue
		}
		spill = copyGoogleKeyword(result, e.key, e.val, spill)
	}
	scalarizeRemainingTypeArray(result)
	if hasConst {
		applyConstToEnum(result, constVal)
	}
	inferBareEnumType(result)
	collapseResultNullType(result)
	addPropertyOrdering(result)
	ensureObjectProperties(result)
	applyDescriptionSpill(result, spill)
	return finalizeGoogleNode(result, boolSubschema)
}

func copyGoogleKeyword(result *schemaObject, key string, val any, spill []schemaEntry) []schemaEntry {
	if googleUnsupportedFields[key] {
		if googleLiftableFields[key] {
			return append(spill, schemaEntry{key: key, val: val})
		}
		return spill
	}
	if key == "not" && hasUnrepresentableGoogleEnum(val, false) {
		return spill
	}
	switch classifyGoogleChild(key) {
	case childSchemaMap:
		result.set(key, normalizeGoogleNode(val, true, true))
	case childSubschema:
		result.set(key, normalizeGoogleNode(val, false, true))
	case childOpaque:
		result.set(key, val)
	}
	return spill
}

type schemaChildKind uint8

const (
	childOpaque schemaChildKind = iota
	childSubschema
	childSchemaMap
)

func classifyGoogleChild(key string) schemaChildKind {
	if subschemaMapKeys[key] {
		return childSchemaMap
	}
	if subschemaValueKeys[key] || subschemaArrayKeys[key] {
		return childSubschema
	}
	return childOpaque
}

func hasUnrepresentableGoogleEnum(val any, insideMap bool) bool {
	switch v := val.(type) {
	case []any:
		for _, item := range v {
			if hasUnrepresentableGoogleEnum(item, false) {
				return true
			}
		}
		return false
	case *schemaObject:
		return objectHasUnrepresentableEnum(v, insideMap)
	default:
		return false
	}
}

func objectHasUnrepresentableEnum(obj *schemaObject, insideMap bool) bool {
	if !insideMap {
		if isBadGoogleEnum(obj) {
			return true
		}
	}
	for _, e := range obj.entries {
		kind := classifyGoogleChild(e.key)
		if insideMap {
			kind = childSubschema
		}
		if kind != childOpaque && hasUnrepresentableGoogleEnum(e.val, kind == childSchemaMap) {
			return true
		}
	}
	return false
}

func isBadGoogleEnum(obj *schemaObject) bool {
	if rawEnum, ok := obj.get("enum"); ok {
		if arr, isArr := rawEnum.([]any); isArr && !isAllStringEnum(arr) {
			return true
		}
	}
	if rawConst, ok := obj.get("const"); ok {
		if _, isStr := rawConst.(string); !isStr {
			return true
		}
	}
	return false
}

func scalarizeRemainingTypeArray(result *schemaObject) {
	rawType, ok := result.get("type")
	if !ok {
		return
	}
	arr, ok := rawType.([]any)
	if !ok {
		return
	}
	nonNull, sawNull := collectTypeStrings(arr)
	if sawNull {
		result.set("nullable", true)
	}
	chosen := ""
	if len(nonNull) > 0 {
		chosen = nonNull[0]
	} else if sawNull {
		chosen = "null"
	}
	if chosen == "" {
		result.delete("type")
		return
	}
	result.set("type", chosen)
	dropForeignTypeKeys(result, chosen)
}

func dropForeignTypeKeys(obj *schemaObject, typ string) {
	allowed := typeSpecificKeys[typ]
	kept := obj.entries[:0]
	for _, e := range obj.entries {
		if isAnyTypeSpecificKey(e.key) && !allowed[e.key] {
			continue
		}
		kept = append(kept, e)
	}
	obj.entries = kept
}

func applyConstToEnum(result *schemaObject, val any) {
	var existing []any
	if raw, ok := result.get("enum"); ok {
		if arr, isArr := raw.([]any); isArr {
			existing = slices.Clone(arr)
		}
	}
	existing = appendUniqueValue(existing, val)
	result.set("enum", existing)
	if _, hasType := result.get("type"); !hasType {
		if typ := inferJSONType(val); typ != "" {
			result.set("type", typ)
		}
	}
}

func inferBareEnumType(result *schemaObject) {
	if _, has := result.get("type"); has {
		return
	}
	if _, has := result.get("anyOf"); has {
		return
	}
	if _, has := result.get("oneOf"); has {
		return
	}
	raw, ok := result.get("enum")
	if !ok {
		return
	}
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return
	}
	nonNull, sawNull := inferEnumTypes(arr)
	if !sawNull && len(nonNull) == 1 {
		result.set("type", nonNull[0])
	}
}

func collapseResultNullType(result *schemaObject) {
	if raw, ok := result.get("type"); ok && raw == "null" {
		result.delete("type")
		result.set("nullable", true)
	}
}

func addPropertyOrdering(result *schemaObject) {
	if raw, ok := result.get("type"); !ok || raw != "object" {
		return
	}
	if _, has := result.get("propertyOrdering"); has {
		return
	}
	rawProps, ok := result.get("properties")
	if !ok {
		return
	}
	props, ok := rawProps.(*schemaObject)
	if !ok || len(props.entries) <= 1 {
		return
	}
	order := make([]any, len(props.entries))
	for i, e := range props.entries {
		order[i] = e.key
	}
	result.set("propertyOrdering", order)
}

func ensureObjectProperties(result *schemaObject) {
	if raw, ok := result.get("type"); !ok || raw != "object" {
		return
	}
	if _, has := result.get("properties"); !has {
		result.set("properties", &schemaObject{})
	}
}

func applyDescriptionSpill(result *schemaObject, spill []schemaEntry) {
	if len(spill) == 0 {
		return
	}
	var parts []string
	for _, e := range spill {
		parts = append(parts, e.key+": "+formatSpillValue(e.val))
	}
	note := strings.Join(parts, ", ")
	existing, _ := result.get("description")
	base, _ := existing.(string)
	if base != "" {
		result.set("description", base+" ("+note+")")
		return
	}
	result.set("description", note)
}

func formatSpillValue(val any) string {
	switch v := val.(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case jsonNumber:
		return string(v)
	default:
		var buf bytes.Buffer
		enc := model.NewJSONEncoder(&buf)
		encodeSchemaValue(enc, val)
		return buf.String()
	}
}

func finalizeGoogleNode(result *schemaObject, boolSubschema bool) *schemaObject {
	if !boolSubschema {
		return result
	}
	raw, ok := result.get("enum")
	if !ok {
		return result
	}
	arr, ok := raw.([]any)
	if !ok || !isAllStringEnum(arr) {
		result.delete("enum")
	}
	return result
}

func isAllStringEnum(arr []any) bool {
	if len(arr) == 0 {
		return false
	}
	for _, item := range arr {
		if _, isStr := item.(string); !isStr {
			return false
		}
	}
	return true
}

func inferJSONType(val any) string {
	switch val.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case jsonNumber:
		return "number"
	case []any:
		return "array"
	case *schemaObject:
		return "object"
	default:
		return ""
	}
}

func appendUniqueValue(items []any, target any) []any {
	targetJSON := marshalSchemaValue(target)
	for _, existing := range items {
		if marshalSchemaValue(existing) == targetJSON {
			return items
		}
	}
	return append(items, target)
}

func marshalSchemaValue(val any) string {
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	encodeSchemaValue(enc, val)
	return buf.String()
}
