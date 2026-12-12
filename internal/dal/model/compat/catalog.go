package compat

import (
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
)

type Catalog struct {
	Seeded         []model.Model
	Filter         func(model.Model) bool
	Enrich         func(model.Model) model.Model
	FallbackOnly   bool
	ContextWindows map[string]int
}

func (c Catalog) Apply(listed []model.Model) []model.Model {
	if len(listed) == 0 {
		return c.Fallback()
	}
	byID := c.seedIndex()
	seen := make(map[string]bool, len(listed))
	out := make([]model.Model, 0, len(listed)+len(c.Seeded))
	for _, item := range listed {
		if c.Filter != nil && !c.Filter(item) {
			continue
		}
		item = c.enrichItem(item, byID)
		seen[strings.ToLower(item.ID)] = true
		out = append(out, item)
	}
	if !c.FallbackOnly {
		out = c.appendMissingSeeds(out, seen)
	}
	return out
}

func (c Catalog) Fallback() []model.Model {
	out := make([]model.Model, 0, len(c.Seeded))
	for _, item := range c.Seeded {
		out = append(out, c.applyWindow(cloneModel(item)))
	}
	return out
}

func (c Catalog) seedIndex() map[string]model.Model {
	index := make(map[string]model.Model, len(c.Seeded))
	for _, item := range c.Seeded {
		index[strings.ToLower(item.ID)] = item
	}
	return index
}

func (c Catalog) enrichItem(item model.Model, seeds map[string]model.Model) model.Model {
	if seed, ok := seeds[strings.ToLower(item.ID)]; ok {
		item = MergeSeed(item, seed)
	}
	if c.Enrich != nil {
		item = c.Enrich(item)
	}
	return c.applyWindow(item)
}

func (c Catalog) appendMissingSeeds(out []model.Model, seen map[string]bool) []model.Model {
	for _, seed := range c.Seeded {
		if !seen[strings.ToLower(seed.ID)] {
			out = append(out, c.applyWindow(cloneModel(seed)))
		}
	}
	return out
}

func (c Catalog) applyWindow(item model.Model) model.Model {
	item.Context = model.ContextWindow(item.ID, item.Context, c.ContextWindows)
	return item
}

func MergeSeed(listed, seed model.Model) model.Model {
	if seed.Context > 0 {
		listed.Context = seed.Context
	}
	if seed.MaxOutput > 0 {
		listed.MaxOutput = seed.MaxOutput
	}
	if len(seed.Efforts) > 0 {
		listed.Efforts = slices.Clone(seed.Efforts)
	}
	listed.Images = listed.Images || seed.Images
	listed.ToolChoice = seed.ToolChoice
	return listed
}

func cloneModel(item model.Model) model.Model {
	item.Efforts = slices.Clone(item.Efforts)
	return item
}

func containsAnyLower(s string, patterns ...string) bool {
	for _, pattern := range patterns {
		if strings.Contains(s, pattern) {
			return true
		}
	}
	return false
}

func hasAnyPrefixLower(s string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}
