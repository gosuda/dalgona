package cursor

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/cursor/wire"
)

const (
	defaultContextWindow = 200000
	context1MWindow      = 1000000
	defaultMaxOutput     = 64000
)

var (
	name1MPattern      = regexp.MustCompile(`(?i)\b1m\b`)
	maxMode1MIDPattern = regexp.MustCompile(`(?i)claude|gemini`)
	canonicalEfforts   = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	levelTokens        = []string{"minimal", "low", "medium", "extra-high", "high", "xhigh", "max", "none"}
	repOrder           = []string{"medium", "low", "minimal", "high", "xhigh", "extra-high", "max", "none"}
)

type levelSpec struct {
	value       string
	byVariantID bool
}

type modelCapability struct {
	window         int
	maxWindow      int
	parameterOrder []string
	defaultContext string
	requestContext string
	levels         map[string]levelSpec
}

type modelMeta struct {
	capabilityID    string
	thinkingMode    bool
	hasThinkingMode bool
	maxMode         bool
	representative  string
	variantIDs      map[string]string
	window          int
}

func makeLevels(byVariant bool, values ...string) map[string]levelSpec {
	out := make(map[string]levelSpec, len(values))
	for _, v := range values {
		key := v
		if v == "none" {
			key = "off"
		}
		out[key] = levelSpec{value: v, byVariantID: byVariant}
	}
	return out
}

func claudeCap(window, maxWindow int, defaultContext string, levels ...string) modelCapability {
	reqCtx := defaultContext
	if window >= context1MWindow {
		reqCtx = "1m"
	}
	return modelCapability{
		window:         window,
		maxWindow:      maxWindow,
		parameterOrder: []string{"thinking", "context", "effort"},
		defaultContext: defaultContext,
		requestContext: reqCtx,
		levels:         makeLevels(false, levels...),
	}
}

func gptCap(window, maxWindow int, order []string, levels ...string) modelCapability {
	var reqCtx string
	if slices.Contains(order, "context") && window >= context1MWindow {
		reqCtx = "1m"
	}
	defCtx := ""
	if maxWindow > 0 {
		defCtx = "272k"
	}
	return modelCapability{
		window:         window,
		maxWindow:      maxWindow,
		parameterOrder: order,
		defaultContext: defCtx,
		requestContext: reqCtx,
		levels:         makeLevels(false, levels...),
	}
}

func servedCap(window, maxWindow int, order []string, levels ...string) modelCapability {
	var defCtx string
	if slices.Contains(order, "context") {
		switch window {
		case 300000:
			defCtx = "300k"
		case 256000:
			defCtx = "256k"
		}
	}
	return modelCapability{
		window:         window,
		maxWindow:      maxWindow,
		parameterOrder: order,
		defaultContext: defCtx,
		requestContext: defCtx,
		levels:         makeLevels(false, levels...),
	}
}

var cursorCapabilities = buildCapabilityTable()

func buildCapabilityTable() map[string]modelCapability {
	gptOrder := []string{"context", "reasoning", "fast"}
	lowToMax := []string{"low", "medium", "high", "xhigh", "max"}
	minToMax := []string{"minimal", "low", "medium", "high", "xhigh", "max"}

	table := map[string]modelCapability{
		"claude-fable-5":    claudeCap(1000000, 1000000, "300k", lowToMax...),
		"claude-sonnet-5":   claudeCap(1000000, 1000000, "300k", lowToMax...),
		"claude-opus-4-7":   claudeCap(1000000, 1000000, "300k", lowToMax...),
		"claude-opus-4-8":   claudeCap(1000000, 1000000, "300k", lowToMax...),
		"claude-opus-5":     claudeCap(1000000, 1000000, "300k", lowToMax...),
		"claude-4.6-opus":   claudeCap(1000000, 1000000, "200k", "high", "max"),
		"claude-4.6-sonnet": claudeCap(1000000, 1000000, "200k", "medium"),
		"claude-4.5-opus": {
			window:         200000,
			parameterOrder: []string{"thinking"},
			levels:         makeLevels(true, "high"),
		},
		"gpt-5.6-sol":   gptCap(1000000, 1000000, gptOrder, "none", "low", "medium", "high", "xhigh", "max"),
		"gpt-5.6-luna":  gptCap(1000000, 1000000, gptOrder, "none", "low", "medium", "high", "xhigh", "max"),
		"gpt-5.6-terra": gptCap(272000, 272000, gptOrder, "none", "low", "medium", "high", "xhigh", "max"),
		"gpt-5.5":       buildGPT55Cap(gptOrder),
		"gpt-5.3-codex": {
			window:         400000,
			parameterOrder: []string{"reasoning", "fast"},
			levels: map[string]levelSpec{
				"low":    {value: "low"},
				"medium": {value: "medium"},
				"high":   {value: "high"},
				"xhigh":  {value: "extra-high"},
			},
		},
		"gpt-5.1":           gptCap(400000, 0, []string{"reasoning"}, "low", "high"),
		"gpt-5.2":           buildGPT52Cap(),
		"gpt-5.4":           buildGPT54Cap(),
		"gpt-5.4-mini":      {window: 400000, levels: makeLevels(true, "none", "low", "medium", "high", "xhigh")},
		"gpt-5.4-nano":      gptCap(400000, 0, []string{"reasoning"}, "none", "low", "medium", "high", "xhigh"),
		"gemini-3.7-flash":  {window: 1048576, parameterOrder: []string{"effort"}, levels: makeLevels(false, "low", "medium", "high")},
		"gemini-3.6-flash":  {window: 1048576, levels: makeLevels(true, "minimal", "low", "medium", "high")},
		"cursor-grok-4.6":   {window: 500000, parameterOrder: []string{"effort", "fast"}, levels: makeLevels(false, "low", "medium", "high", "xhigh")},
		"cursor-grok-4.5":   {window: 500000, levels: makeLevels(true, "low", "medium", "high")},
		"glm-5.2":           {window: 1000000, parameterOrder: []string{"reasoning"}, levels: makeLevels(false, "high", "max")},
		"kimi-k3":           {window: 1048576, parameterOrder: []string{"reasoning"}, levels: makeLevels(false, "low", "high", "max")},
		"composer-2.5":      {window: 200000, parameterOrder: []string{"fast"}},
		"claude-haiku-4-5":  {window: 200000, parameterOrder: []string{"thinking"}},
		"claude-4-sonnet":   {window: 200000, parameterOrder: []string{"thinking", "context"}, defaultContext: "200k"},
		"claude-4.5-sonnet": {window: 200000, parameterOrder: []string{"thinking", "context"}, defaultContext: "200k"},
		"kimi-k2.7-code":    {window: 262144},
		"gemini-3-flash":    {window: 1000000},
		"gemini-3.1-pro":    {window: 1000000},
		"gemini-3.5-flash":  {window: 1048576},
		"gpt-5-mini":        {window: 400000},
		"claude-opus-5-5":   servedCap(300000, 1000000, []string{"context", "effort", "fast"}, lowToMax...),
		"claude-fable-5-1":  servedCap(300000, 1000000, []string{"thinking", "context", "effort"}, lowToMax...),
		"claude-fable-5-2":  servedCap(300000, 1000000, []string{"thinking", "context", "effort"}, lowToMax...),
		"claude-sonnet-5-5": servedCap(300000, 1000000, []string{"context", "reasoning_effort"}, lowToMax...),
		"claude-haiku-5-5":  servedCap(300000, 1000000, []string{"thinking", "context", "reasoning_effort"}, lowToMax...),
		"muse-wonder-1.0":   servedCap(300000, 1000000, []string{"context", "reasoning_effort"}, minToMax...),
		"muse-spark-1.3":    servedCap(300000, 1000000, []string{"context", "effort"}, minToMax...),
		"grok-4.7":          servedCap(256000, 500000, []string{"context", "reasoning_effort", "fast"}, "low", "medium", "high", "xhigh"),
		"gemini-4-argon":    servedCap(200000, 0, []string{"reasoning_effort"}, "low", "medium", "high"),
		"gemini-3.8-flash":  servedCap(200000, 0, []string{"reasoning_effort"}, "low", "medium", "high"),
		"default":           servedCap(256000, 0, nil),
	}
	return table
}

func buildGPT55Cap(order []string) modelCapability {
	levels := makeLevels(false, "none", "low", "medium", "high")
	levels["xhigh"] = levelSpec{value: "extra-high"}
	return modelCapability{
		window:         1000000,
		maxWindow:      1000000,
		parameterOrder: order,
		defaultContext: "272k",
		requestContext: "1m",
		levels:         levels,
	}
}

func buildGPT52Cap() modelCapability {
	levels := makeLevels(false, "low", "high")
	levels["xhigh"] = levelSpec{value: "xhigh", byVariantID: true}
	return modelCapability{window: 400000, parameterOrder: []string{"reasoning"}, levels: levels}
}

func buildGPT54Cap() modelCapability {
	levels := makeLevels(false, "low", "medium", "high")
	levels["xhigh"] = levelSpec{value: "xhigh", byVariantID: true}
	return modelCapability{window: 400000, parameterOrder: []string{"reasoning"}, levels: levels}
}

type variantParse struct {
	baseID   string
	level    string
	thinking *bool
	fast     bool
}

func parseCursorVariantID(originalID string) variantParse {
	rest := originalID
	fast := false
	if before, ok := strings.CutSuffix(rest, "-fast"); ok {
		fast = true
		rest = before
	}
	if base, lvl, ok := cutThinkingLevel(rest); ok {
		t := true
		return variantParse{baseID: base, level: lvl, thinking: &t, fast: fast}
	}
	if before, ok := strings.CutSuffix(rest, "-thinking"); ok {
		t := true
		return variantParse{baseID: before, thinking: &t, fast: fast}
	}
	for _, token := range levelTokens {
		if base, ok := strings.CutSuffix(rest, "-"+token); ok {
			f := false
			return variantParse{baseID: base, level: token, thinking: &f, fast: fast}
		}
	}
	return variantParse{baseID: rest, fast: fast}
}

func cutThinkingLevel(rest string) (string, string, bool) {
	for _, token := range levelTokens {
		if base, ok := strings.CutSuffix(rest, "-thinking-"+token); ok {
			return base, token, true
		}
		if base, ok := strings.CutSuffix(rest, "-"+token+"-thinking"); ok {
			return base, token, true
		}
	}
	return "", "", false
}

func normalizeDerivedLevel(token string) (string, bool) {
	switch token {
	case "none":
		return "off", true
	case "extra-high":
		return "xhigh", true
	case "minimal", "low", "medium", "high", "xhigh", "max":
		return token, true
	default:
		return "", false
	}
}

type rawCatalogItem struct {
	id         string
	rawContext int
	maxMode    bool
}

type groupMember struct {
	raw    rawCatalogItem
	alias  variantAlias
	parsed variantParse
}

type derivedFamily struct {
	targetID string
	levels   map[string]bool
	members  []derivedMember
}

type derivedMember struct {
	id     string
	level  string
	suffix string
}

func deriveVariantAliases(rawIDs []string) map[string]variantAlias {
	rawSet := make(map[string]bool, len(rawIDs))
	for _, id := range rawIDs {
		rawSet[id] = true
	}
	families := collectDerivedFamilies(rawIDs)
	out := make(map[string]variantAlias)
	for _, fam := range families {
		if len(fam.levels) < 2 || staticTargetIDs[fam.targetID] || rawSet[fam.targetID] {
			continue
		}
		if _, isStaticAlias := staticVariantAliases[fam.targetID]; isStaticAlias {
			continue
		}
		for _, id := range chooseDerivedMembers(fam.members) {
			out[id] = variantAlias{targetID: fam.targetID, legacyVariantID: id}
		}
	}
	return out
}

func collectDerivedFamilies(rawIDs []string) map[string]*derivedFamily {
	families := make(map[string]*derivedFamily)
	for _, id := range rawIDs {
		targetID, member, ok := derivedMemberFor(id)
		if !ok {
			continue
		}
		fam := families[targetID]
		if fam == nil {
			fam = &derivedFamily{targetID: targetID, levels: make(map[string]bool)}
			families[targetID] = fam
		}
		fam.levels[member.level] = true
		fam.members = append(fam.members, member)
	}
	return families
}

func derivedMemberFor(id string) (string, derivedMember, bool) {
	if _, ok := staticVariantAliases[id]; ok {
		return "", derivedMember{}, false
	}
	parsed := parseCursorVariantID(id)
	if parsed.fast || parsed.level == "" || parsed.baseID == "" {
		return "", derivedMember{}, false
	}
	norm, ok := normalizeDerivedLevel(parsed.level)
	if !ok {
		return "", derivedMember{}, false
	}
	targetID := parsed.baseID
	if parsed.thinking != nil && *parsed.thinking {
		targetID += "-thinking"
	}
	return targetID, derivedMember{id: id, level: norm, suffix: parsed.level}, true
}

func chooseDerivedMembers(members []derivedMember) map[string]string {
	chosen := make(map[string]string)
	for _, m := range members {
		prev, ok := chosen[m.level]
		if !ok || preferDerivedID(m.id, m.level, m.suffix, prev) {
			chosen[m.level] = m.id
		}
	}
	return chosen
}

func preferDerivedID(id, level, suffix, prev string) bool {
	prevSuffix := parseCursorVariantID(prev).level
	exact := suffix == level
	prevExact := prevSuffix == level
	if exact != prevExact {
		return exact
	}
	return id < prev
}

func normalizeUsableCatalog(details []wire.ModelDetails, overrides map[string]int) ([]model.Model, map[string]modelMeta) {
	rawItems := extractRawItems(details)
	rawIDs := make([]string, len(rawItems))
	for i, item := range rawItems {
		rawIDs[i] = item.id
	}
	derived := deriveVariantAliases(rawIDs)
	order, groups := groupCatalogItems(rawItems, derived)

	models := make([]model.Model, 0, len(order))
	metaMap := make(map[string]modelMeta, len(rawItems)+len(order))
	for _, key := range order {
		members := groups[key]
		if shouldEmitGrouped(members) {
			entry, meta := buildGroupedEntry(members, derived, overrides)
			models = append(models, entry)
			metaMap[entry.ID] = meta
			for _, m := range members {
				metaMap[m.raw.id] = meta
			}
			continue
		}
		for _, m := range members {
			entry, meta := buildFlatEntry(m, overrides)
			models = append(models, entry)
			metaMap[entry.ID] = meta
		}
	}
	return models, metaMap
}

func extractRawItems(details []wire.ModelDetails) []rawCatalogItem {
	items := make([]rawCatalogItem, 0, len(details))
	seen := make(map[string]bool, len(details))
	for i := range details {
		id := strings.TrimSpace(string(details[i].ModelIDView))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		items = append(items, rawCatalogItem{
			id:         id,
			rawContext: inferRawContext(id, &details[i]),
			maxMode:    details[i].MaxMode,
		})
	}
	return items
}

func inferRawContext(id string, d *wire.ModelDetails) int {
	labeled1M := name1MPattern.MatchString(id) ||
		name1MPattern.MatchString(string(d.DisplayNameView)) ||
		name1MPattern.MatchString(string(d.DisplayShortView)) ||
		name1MPattern.MatchString(string(d.DisplayModelIDView)) ||
		slices.ContainsFunc(d.Aliases, func(a []byte) bool { return name1MPattern.MatchString(string(a)) })
	if labeled1M || (d.MaxMode && maxMode1MIDPattern.MatchString(id)) {
		return context1MWindow
	}
	return defaultContextWindow
}

func groupCatalogItems(items []rawCatalogItem, derived map[string]variantAlias) ([]string, map[string][]groupMember) {
	groups := make(map[string][]groupMember)
	var order []string
	for _, raw := range items {
		parsed := parseCursorVariantID(raw.id)
		alias, ok := staticVariantAliases[raw.id]
		if !ok {
			alias, ok = derived[raw.id]
		}
		key := "unknown:" + parsed.baseID + ":" + raw.id
		if ok {
			key = alias.targetID + ":" + strconv.FormatBool(parsed.fast)
		} else {
			alias = variantAlias{targetID: raw.id, legacyVariantID: raw.id}
		}
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], groupMember{raw: raw, alias: alias, parsed: parsed})
	}
	return order, groups
}

func shouldEmitGrouped(members []groupMember) bool {
	if len(members) == 0 || members[0].parsed.fast {
		return false
	}
	isGrouped := len(members) > 1 || members[0].alias.targetID != members[0].raw.id
	if !isGrouped {
		return false
	}
	for _, m := range members {
		if m.parsed.level != "" && m.parsed.level != "none" {
			return true
		}
	}
	return false
}

func buildGroupedEntry(members []groupMember, derived map[string]variantAlias, overrides map[string]int) (model.Model, modelMeta) {
	first := members[0]
	isDerived := true
	for _, m := range members {
		if _, ok := derived[m.raw.id]; !ok {
			isDerived = false
			break
		}
	}
	baseID := parseCursorVariantID(first.alias.targetID).baseID
	if isDerived {
		baseID = first.parsed.baseID
	}
	capSpec, hasCap := cursorCapabilities[baseID]
	efforts, variantIDs := groupEffortsAndVariants(members, capSpec, hasCap, isDerived)
	win := resolvedGroupWindow(members, capSpec, hasCap)
	ctxWin := model.ContextWindow(first.alias.targetID, win, overrides)
	maxMode := slices.ContainsFunc(members, func(m groupMember) bool { return m.raw.maxMode })

	meta := modelMeta{
		capabilityID:   baseID,
		maxMode:        maxMode,
		representative: pickRepresentativeVariant(members),
		variantIDs:     variantIDs,
		window:         ctxWin,
	}
	if strings.HasPrefix(baseID, "claude-") && first.parsed.thinking != nil {
		meta.hasThinkingMode = true
		meta.thinkingMode = *first.parsed.thinking
	}
	return model.Model{
		ID:         first.alias.targetID,
		Context:    ctxWin,
		MaxOutput:  defaultMaxOutput,
		Efforts:    efforts,
		ToolChoice: true,
	}, meta
}

func groupEffortsAndVariants(members []groupMember, capSpec modelCapability, hasCap, isDerived bool) ([]string, map[string]string) {
	if isDerived {
		return derivedEffortsAndVariants(members)
	}
	return staticEfforts(members, capSpec, hasCap), nil
}

func derivedEffortsAndVariants(members []groupMember) ([]string, map[string]string) {
	variantIDs := make(map[string]string, len(members))
	for _, m := range members {
		norm, ok := normalizeDerivedLevel(m.parsed.level)
		if ok && variantIDs[norm] == "" {
			variantIDs[norm] = m.raw.id
		}
	}
	return orderedEfforts(variantIDs), variantIDs
}

func staticEfforts(members []groupMember, capSpec modelCapability, hasCap bool) []string {
	observed := make(map[string]bool, len(members))
	for _, m := range members {
		if m.parsed.level != "" {
			observed[m.parsed.level] = true
		}
	}
	var efforts []string
	for _, lvl := range canonicalEfforts {
		if matchesObservedEffort(lvl, observed, capSpec, hasCap) {
			efforts = append(efforts, lvl)
		}
	}
	return efforts
}

func matchesObservedEffort(lvl string, observed map[string]bool, capSpec modelCapability, hasCap bool) bool {
	if hasCap {
		spec, ok := capSpec.levels[lvl]
		return ok && (observed[lvl] || observed[spec.value])
	}
	return observed[lvl] || (lvl == "xhigh" && observed["extra-high"])
}

func orderedEfforts(present map[string]string) []string {
	var out []string
	for _, lvl := range canonicalEfforts {
		if _, ok := present[lvl]; ok {
			out = append(out, lvl)
		}
	}
	return out
}

func resolvedGroupWindow(members []groupMember, capSpec modelCapability, hasCap bool) int {
	if hasCap {
		return capSpec.window
	}
	win := defaultContextWindow
	for _, m := range members {
		if m.raw.rawContext > win {
			win = m.raw.rawContext
		}
	}
	return win
}

func pickRepresentativeVariant(members []groupMember) string {
	pool := make([]groupMember, 0, len(members))
	for _, m := range members {
		if m.parsed.level != "" && m.parsed.level != "none" {
			pool = append(pool, m)
		}
	}
	if len(pool) == 0 {
		pool = members
	}
	best := pool[0].alias.legacyVariantID
	bestRank := repRank(pool[0].parsed.level)
	for _, m := range pool[1:] {
		r := repRank(m.parsed.level)
		if r < bestRank || (r == bestRank && m.alias.legacyVariantID < best) {
			best = m.alias.legacyVariantID
			bestRank = r
		}
	}
	return best
}

func repRank(level string) int {
	if level == "" {
		level = "none"
	}
	if idx := slices.Index(repOrder, level); idx >= 0 {
		return idx
	}
	return len(repOrder)
}

func buildFlatEntry(m groupMember, overrides map[string]int) (model.Model, modelMeta) {
	capSpec, hasCap := cursorCapabilities[m.parsed.baseID]
	win := m.raw.rawContext
	var efforts []string
	if hasCap {
		win = capSpec.window
		if !m.parsed.fast && m.parsed.level == "" && len(capSpec.levels) > 0 {
			efforts = capabilityEfforts(capSpec)
		}
	}
	ctxWin := model.ContextWindow(m.raw.id, win, overrides)
	meta := modelMeta{
		capabilityID: m.parsed.baseID,
		maxMode:      m.raw.maxMode,
		window:       ctxWin,
	}
	return model.Model{
		ID:         m.raw.id,
		Context:    ctxWin,
		MaxOutput:  defaultMaxOutput,
		Efforts:    efforts,
		ToolChoice: true,
	}, meta
}

func capabilityEfforts(capSpec modelCapability) []string {
	var out []string
	for _, lvl := range canonicalEfforts {
		if _, ok := capSpec.levels[lvl]; ok {
			out = append(out, lvl)
		}
	}
	return out
}

func resolveRequestedModel(
	modelID string,
	reasoning string,
	meta *modelMeta,
	overrides map[string]int,
) (*wire.RequestedModel, *wire.ModelDetails) {
	var maxMode bool
	var capID string
	var thinkingMode bool
	var hasThinking bool
	var rep string
	var variantIDs map[string]string
	if meta != nil {
		maxMode = meta.maxMode
		capID = meta.capabilityID
		thinkingMode = meta.thinkingMode
		hasThinking = meta.hasThinkingMode
		rep = meta.representative
		variantIDs = meta.variantIDs
	} else {
		parsed := parseCursorVariantID(modelID)
		capID = parsed.baseID
		if parsed.thinking != nil {
			hasThinking = true
			thinkingMode = *parsed.thinking
		}
	}
	wireID, params := resolveSelectionFields(modelID, reasoning, selectionInput{
		capID:        capID,
		thinkingMode: thinkingMode,
		hasThinking:  hasThinking,
		rep:          rep,
		variantIDs:   variantIDs,
		meta:         meta,
		overrides:    overrides,
	})
	reqModel := &wire.RequestedModel{
		ModelIDView: []byte(wireID),
		MaxMode:     maxMode,
		Parameters:  params,
	}
	details := &wire.ModelDetails{
		ModelIDView:        []byte(wireID),
		DisplayModelIDView: []byte(modelID),
		MaxMode:            maxMode,
	}
	return reqModel, details
}

type selectionInput struct {
	capID        string
	thinkingMode bool
	hasThinking  bool
	rep          string
	variantIDs   map[string]string
	meta         *modelMeta
	overrides    map[string]int
}

func resolveSelectionFields(modelID, reasoning string, in selectionInput) (string, []wire.ModelParameter) {
	if reasoning == "" || reasoning == "default" {
		return cmp.Or(in.rep, modelID), nil
	}
	if id := in.variantIDs[reasoning]; id != "" {
		return id, nil
	}
	if in.variantIDs != nil {
		return cmp.Or(in.rep, modelID), nil
	}
	return resolveCapabilitySelection(modelID, reasoning, in)
}

func resolveCapabilitySelection(modelID, reasoning string, in selectionInput) (string, []wire.ModelParameter) {
	capSpec, hasCap := cursorCapabilities[in.capID]
	spec, hasLevel := capSpec.levels[reasoning]
	if !hasCap || !hasLevel {
		return cmp.Or(in.rep, modelID), nil
	}
	if suffixID := findSuffixAlias(in.capID, in.hasThinking && in.thinkingMode, reasoning, spec.value); suffixID != "" {
		return suffixID, nil
	}
	if spec.byVariantID {
		return cmp.Or(in.rep, modelID), nil
	}
	return in.capID, buildWireParameters(modelID, capSpec, spec.value, in)
}

func findSuffixAlias(capID string, thinking bool, level, value string) string {
	suffixes := []string{value}
	if value != level {
		suffixes = append(suffixes, level)
	}
	if level == "off" {
		suffixes = []string{"none"}
	}
	for _, suffix := range suffixes {
		candidates := []string{capID + "-" + suffix}
		if thinking {
			candidates = []string{capID + "-thinking-" + suffix, capID + "-" + suffix + "-thinking"}
		}
		for _, candidate := range candidates {
			if alias, ok := staticVariantAliases[candidate]; ok {
				return alias.legacyVariantID
			}
		}
	}
	return ""
}

func buildWireParameters(modelID string, capSpec modelCapability, value string, in selectionInput) []wire.ModelParameter {
	params := make([]wire.ModelParameter, 0, len(capSpec.parameterOrder))
	for _, id := range capSpec.parameterOrder {
		switch id {
		case "thinking":
			v := "false"
			if in.hasThinking && in.thinkingMode {
				v = "true"
			}
			params = append(params, wire.ModelParameter{IDView: []byte(id), ValueView: []byte(v)})
		case "context":
			if ctxVal := resolveContextParam(modelID, capSpec, in.meta, in.overrides); ctxVal != "" {
				params = append(params, wire.ModelParameter{IDView: []byte(id), ValueView: []byte(ctxVal)})
			}
		case "effort", "reasoning", "reasoning_effort":
			params = append(params, wire.ModelParameter{IDView: []byte(id), ValueView: []byte(value)})
		case "fast":
			params = append(params, wire.ModelParameter{IDView: []byte(id), ValueView: []byte("false")})
		}
	}
	return params
}

func resolveContextParam(modelID string, capSpec modelCapability, meta *modelMeta, overrides map[string]int) string {
	if override := overrides[modelID]; override > 0 {
		switch {
		case override >= context1MWindow:
			return "1m"
		case override == 200000:
			return "200k"
		}
	}
	if meta != nil && meta.window >= context1MWindow {
		return "1m"
	}
	return cmp.Or(capSpec.requestContext, capSpec.defaultContext)
}
