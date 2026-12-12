package devin

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/devin/wire"
)

const (
	displayUnspecified     = 0
	displayModelRouter     = 3
	displayQuickReview     = 4
	displayInternalDefault = 6
	familyFastOrder        = 1
	familyThinkingOrder    = 1
	familyContext1MOrder   = 1
)

var orderedEfforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

var effortTokenMap = map[string]string{
	"none":       "off",
	"nothinking": "off",
	"minimal":    "minimal",
	"low":        "low",
	"medium":     "medium",
	"high":       "high",
	"xhigh":      "xhigh",
	"max":        "max",
}

type modelRoute struct {
	wireUID          string
	isAssignRouter   bool
	supportsParallel bool
	maxOutput        int
}

type catalogEntry struct {
	defaultUID       string
	efforts          map[string]string
	isAssignRouter   bool
	supportsParallel bool
	maxOutput        int
}

type catalogStore struct {
	mu      sync.RWMutex
	entries map[string]catalogEntry
}

func (c *catalogStore) replace(entries map[string]catalogEntry) {
	c.mu.Lock()
	c.entries = entries
	c.mu.Unlock()
}

func (c *catalogStore) resolve(modelID, reasoning string) modelRoute {
	c.mu.RLock()
	entry, ok := c.entries[modelID]
	wireUID := modelID
	if ok {
		wireUID = selectLaneUID(entry, reasoning)
		if member, memberOK := c.entries[wireUID]; memberOK {
			entry = member
		}
	}
	c.mu.RUnlock()
	if !ok {
		return modelRoute{
			wireUID:        modelID,
			isAssignRouter: isKnownAssignRouter(modelID),
			maxOutput:      defaultMaxTokens,
		}
	}
	return modelRoute{
		wireUID:          cmp.Or(wireUID, modelID),
		isAssignRouter:   entry.isAssignRouter,
		supportsParallel: entry.supportsParallel,
		maxOutput:        cmp.Or(entry.maxOutput, defaultMaxTokens),
	}
}

func selectLaneUID(entry catalogEntry, reasoning string) string {
	key := normalizeReasoningRequest(reasoning)
	if key != "" {
		if target, ok := entry.efforts[key]; ok {
			return target
		}
	}
	return entry.defaultUID
}

func normalizeReasoningRequest(reasoning string) string {
	switch strings.ToLower(strings.TrimSpace(reasoning)) {
	case "", "default":
		return ""
	case "none", "off":
		return "off"
	default:
		return strings.ToLower(strings.TrimSpace(reasoning))
	}
}

func isKnownAssignRouter(uid string) bool {
	return uid == "adaptive" || uid == "subagent-default"
}

func isFusionPairing(uid string) bool {
	const prefix = "fusion-"
	return strings.HasPrefix(uid, prefix) && strings.Index(uid, "-sidekick-") > len(prefix)
}

func isImageBlindUID(uid string) bool {
	return uid == "swe-1-6" || uid == "swe-1-6-fast"
}

func isFilteredDisplay(displayOption int32) bool {
	return displayOption == displayQuickReview || displayOption == displayInternalDefault
}

type rawModelSpec struct {
	uid              string
	listed           model.Model
	isRouter         bool
	isAssignRouter   bool
	supportsParallel bool
	maxOutput        int
}

type familyLane struct {
	id            string
	members       []string
	defaultMember string
	routing       map[string]string
}

type familyAxes struct {
	effort     string
	thinking   *bool
	fast       bool
	oneMillion bool
}

func buildCatalog(resp *wire.GetCliModelConfigsResponse, contextOverrides map[string]int) ([]model.Model, map[string]catalogEntry) {
	accountDefault := decodeAccountDefault(resp.DefaultOverrideConfigView)
	rawSpecs, byUID, lanes := collectRawSpecs(resp.Models, contextOverrides)
	collapsed, entries := collapseCatalog(rawSpecs, byUID, lanes, accountDefault)
	slices.SortFunc(collapsed, func(a, b model.Model) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return collapsed, entries
}

func decodeAccountDefault(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var override wire.DefaultOverrideModelConfig
	if err := wire.ConsumeDefaultOverrideModelConfig(raw, &override); err != nil {
		return ""
	}
	return strings.TrimSpace(string(override.ModelUIDView))
}

func collectRawSpecs(configs []wire.ClientModelConfig, contextOverrides map[string]int) ([]rawModelSpec, map[string]rawModelSpec, []*familyLane) {
	specs := make([]rawModelSpec, 0, len(configs))
	byUID := make(map[string]rawModelSpec, len(configs))
	laneMap := make(map[string]*familyLane)
	var laneOrder []*familyLane
	for index := range configs {
		spec, ok := parseRawSpec(&configs[index], byUID, contextOverrides)
		if !ok {
			continue
		}
		specs = append(specs, spec)
		byUID[spec.uid] = spec
		if !spec.isRouter {
			laneOrder = collectFamilyLane(laneMap, laneOrder, &configs[index], spec.uid)
		}
	}
	return specs, byUID, laneOrder
}

func parseRawSpec(cfg *wire.ClientModelConfig, seen map[string]rawModelSpec, contextOverrides map[string]int) (rawModelSpec, bool) {
	info, uid, ok := filterRawConfig(cfg, seen)
	if !ok {
		return rawModelSpec{}, false
	}
	features, hasFeatures := decodeFeatures(info.ModelFeaturesView)
	isRouter := info.DisplayOption == displayModelRouter || info.ModelRouter
	supportsImages, supportsTools := specCapabilities(cfg, uid, features, hasFeatures)
	reported := int(cmp.Or(cfg.ContextWindow, info.MaxTokens))
	return rawModelSpec{
		uid: uid,
		listed: model.Model{
			ID:         uid,
			Context:    model.ContextWindow(uid, reported, contextOverrides),
			MaxOutput:  int(info.MaxOutputTokens),
			Images:     supportsImages,
			ToolChoice: supportsTools,
		},
		isRouter:         isRouter,
		isAssignRouter:   isRouter && len(info.HarnessUIDs) == 0,
		supportsParallel: hasFeatures && features.SupportsParallelToolCalls,
		maxOutput:        int(info.MaxOutputTokens),
	}, true
}

func filterRawConfig(cfg *wire.ClientModelConfig, seen map[string]rawModelSpec) (*wire.ModelInfo, string, bool) {
	if cfg.Disabled {
		return nil, "", false
	}
	info := cfg.ModelInfo
	if info == nil {
		info = &wire.ModelInfo{}
	}
	if isFilteredDisplay(info.DisplayOption) {
		return nil, "", false
	}
	uid := strings.TrimSpace(string(cfg.ModelUIDView))
	if uid == "" || isFusionPairing(uid) {
		return nil, "", false
	}
	if _, exists := seen[uid]; exists {
		return nil, "", false
	}
	return info, uid, true
}

func specCapabilities(cfg *wire.ClientModelConfig, uid string, features wire.ModelFeatures, hasFeatures bool) (bool, bool) {
	supportsImages := cfg.SupportsImages
	supportsTools := true
	if hasFeatures {
		supportsImages = features.SupportsImages
		supportsTools = features.SupportsToolCalls
	}
	return supportsImages && !isImageBlindUID(uid), supportsTools
}

func decodeFeatures(raw []byte) (wire.ModelFeatures, bool) {
	if len(raw) == 0 {
		return wire.ModelFeatures{}, false
	}
	var features wire.ModelFeatures
	if err := wire.ConsumeModelFeatures(raw, &features); err != nil {
		return wire.ModelFeatures{}, false
	}
	return features, true
}

func collectFamilyLane(lanes map[string]*familyLane, order []*familyLane, cfg *wire.ClientModelConfig, uid string) []*familyLane {
	meta, ok := decodeFamilyMetadata(cfg.ModelFamilyMetadataView)
	if !ok {
		return order
	}
	baseID := slugify(string(meta.LabelView))
	if baseID == "" {
		return order
	}
	axes := extractFamilyAxes(meta.Entries)
	laneID := buildLaneID(baseID, axes.oneMillion, axes.fast)
	lane, exists := lanes[laneID]
	if !exists {
		lane = &familyLane{id: laneID, routing: make(map[string]string)}
		lanes[laneID] = lane
		order = append(order, lane)
	}
	lane.members = append(lane.members, uid)
	if lane.defaultMember == "" && (cfg.DefaultModelInFamily || meta.DefaultModelInFamily) {
		lane.defaultMember = uid
	}
	if axes.effort != "" && lane.routing[axes.effort] == "" {
		lane.routing[axes.effort] = uid
	}
	return order
}

func decodeFamilyMetadata(raw []byte) (wire.ModelFamilyMetadata, bool) {
	if len(raw) == 0 {
		return wire.ModelFamilyMetadata{}, false
	}
	var meta wire.ModelFamilyMetadata
	if err := wire.ConsumeModelFamilyMetadata(raw, &meta); err != nil {
		return wire.ModelFamilyMetadata{}, false
	}
	if strings.TrimSpace(string(meta.LabelView)) == "" {
		return wire.ModelFamilyMetadata{}, false
	}
	return meta, true
}

func extractFamilyAxes(entries []wire.ModelFamilyMetadataEntry) familyAxes {
	var axes familyAxes
	for index := range entries {
		entry := &entries[index]
		if entry.Value == nil {
			continue
		}
		applyFamilyAxis(&axes, normalizeFamilyKey(string(entry.KeyView)), entry.Value)
	}
	if axes.thinking != nil && !*axes.thinking {
		axes.effort = "off"
	}
	return axes
}

func applyFamilyAxis(axes *familyAxes, key string, value *wire.ModelFamilyMetadataValue) {
	switch key {
	case "fast mode":
		axes.fast = value.Order == familyFastOrder
	case "thinking":
		on := value.Order == familyThinkingOrder
		axes.thinking = &on
	case "1m context":
		axes.oneMillion = value.Order == familyContext1MOrder
	case "effort", "reasoning effort":
		axes.effort = effortTokenMap[normalizeEffortToken(string(value.NameView))]
	}
}

func buildLaneID(baseID string, oneMillion, fast bool) string {
	var b strings.Builder
	b.WriteString(baseID)
	if oneMillion {
		b.WriteString("-1m")
	}
	if fast {
		b.WriteString("-fast")
	}
	return b.String()
}

func collapseCatalog(specs []rawModelSpec, byUID map[string]rawModelSpec, lanes []*familyLane, accountDefault string) ([]model.Model, map[string]catalogEntry) {
	entries := make(map[string]catalogEntry, len(specs)+len(lanes))
	for _, spec := range specs {
		entries[spec.uid] = catalogEntry{
			defaultUID:       spec.uid,
			isAssignRouter:   spec.isAssignRouter,
			supportsParallel: spec.supportsParallel,
			maxOutput:        spec.maxOutput,
		}
	}
	consumed := make(map[string]bool)
	models := make([]model.Model, 0, len(specs))
	for _, lane := range lanes {
		collapsed, entry, ok := buildCollapsedLane(lane, byUID, accountDefault)
		if !ok {
			continue
		}
		for _, member := range lane.members {
			consumed[member] = true
		}
		entries[lane.id] = entry
		models = append(models, collapsed)
	}
	for _, spec := range specs {
		if !consumed[spec.uid] {
			models = append(models, spec.listed)
		}
	}
	return models, entries
}

func buildCollapsedLane(lane *familyLane, byUID map[string]rawModelSpec, accountDefault string) (model.Model, catalogEntry, bool) {
	efforts := laneEfforts(lane.routing)
	if len(efforts) == 0 {
		return model.Model{}, catalogEntry{}, false
	}
	defaultUID := resolveLaneDefault(lane, efforts, accountDefault)
	primary := byUID[defaultUID]
	listed := primary.listed
	listed.ID = lane.id
	listed.Efforts = efforts
	for _, memberUID := range lane.members {
		member := byUID[memberUID]
		listed.Context = max(listed.Context, member.listed.Context)
		listed.MaxOutput = max(listed.MaxOutput, member.listed.MaxOutput)
		listed.Images = listed.Images || member.listed.Images
		listed.ToolChoice = listed.ToolChoice || member.listed.ToolChoice
	}
	entry := catalogEntry{
		defaultUID:       defaultUID,
		efforts:          lane.routing,
		supportsParallel: primary.supportsParallel,
		maxOutput:        listed.MaxOutput,
	}
	return listed, entry, true
}

func laneEfforts(routing map[string]string) []string {
	var efforts []string
	for _, level := range orderedEfforts {
		if routing[level] != "" {
			efforts = append(efforts, level)
		}
	}
	return efforts
}

func resolveLaneDefault(lane *familyLane, efforts []string, accountDefault string) string {
	if accountDefault != "" {
		for _, level := range efforts {
			if lane.routing[level] == accountDefault {
				return accountDefault
			}
		}
	}
	if lane.defaultMember != "" {
		return lane.defaultMember
	}
	return lane.members[0]
}

func normalizeFamilyKey(raw string) string {
	var out strings.Builder
	space := false
	for _, r := range strings.ToLower(raw) {
		if isASCIIAlnum(r) {
			if space && out.Len() > 0 {
				out.WriteByte(' ')
			}
			out.WriteRune(r)
			space = false
			continue
		}
		space = true
	}
	return out.String()
}

func normalizeEffortToken(raw string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(raw) {
		if isASCIIAlnum(r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func slugify(raw string) string {
	var out strings.Builder
	dash := false
	for _, r := range strings.ToLower(raw) {
		if isASCIIAlnum(r) {
			if dash && out.Len() > 0 {
				out.WriteByte('-')
			}
			out.WriteRune(r)
			dash = false
			continue
		}
		dash = true
	}
	return out.String()
}

func isASCIIAlnum(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
}
