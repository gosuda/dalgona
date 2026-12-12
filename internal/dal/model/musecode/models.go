package musecode

import "github.com/gosuda/dalgona/dal/model"

var (
	museFullEfforts        = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	museContributorEfforts = []string{"minimal", "low", "medium", "high", "xhigh"}
)

var seededOrder = []string{
	"muse-spark-1.3",
	"muse-spark-1.3-contributor",
	"muse-wonder-1.0",
	"muse-wonder-1.0-contributor",
	"muse-wonder-full-1.0",
	"muse-wonder-full-1.0-contributor",
	"muse-ember-1.0",
}

func knownModels(overrides map[string]int) map[string]model.Model {
	return map[string]model.Model{
		"muse-spark-1.3": {
			ID:        "muse-spark-1.3",
			Context:   model.ContextWindow("muse-spark-1.3", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museFullEfforts,
			Images:    true,
		},
		"muse-spark-1.3-contributor": {
			ID:        "muse-spark-1.3-contributor",
			Context:   model.ContextWindow("muse-spark-1.3-contributor", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museContributorEfforts,
			Images:    true,
		},
		"muse-wonder-1.0": {
			ID:        "muse-wonder-1.0",
			Context:   model.ContextWindow("muse-wonder-1.0", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museFullEfforts,
			Images:    true,
		},
		"muse-wonder-1.0-contributor": {
			ID:        "muse-wonder-1.0-contributor",
			Context:   model.ContextWindow("muse-wonder-1.0-contributor", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museFullEfforts,
			Images:    true,
		},
		"muse-wonder-full-1.0": {
			ID:        "muse-wonder-full-1.0",
			Context:   model.ContextWindow("muse-wonder-full-1.0", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museFullEfforts,
			Images:    true,
		},
		"muse-wonder-full-1.0-contributor": {
			ID:        "muse-wonder-full-1.0-contributor",
			Context:   model.ContextWindow("muse-wonder-full-1.0-contributor", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museFullEfforts,
			Images:    true,
		},
		"muse-ember-1.0": {
			ID:        "muse-ember-1.0",
			Context:   model.ContextWindow("muse-ember-1.0", 1048576, overrides),
			MaxOutput: 524288,
			Efforts:   museFullEfforts,
			Images:    true,
		},
		"muse-ember-1.1": {
			ID:        "muse-ember-1.1",
			Context:   model.ContextWindow("muse-ember-1.1", 1048576, overrides),
			MaxOutput: 524288,
			Efforts:   museFullEfforts,
			Images:    true,
		},
		"muse-spark-1.2": {
			ID:        "muse-spark-1.2",
			Context:   model.ContextWindow("muse-spark-1.2", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museContributorEfforts,
			Images:    true,
		},
		"muse-spark-1.2-contributor": {
			ID:        "muse-spark-1.2-contributor",
			Context:   model.ContextWindow("muse-spark-1.2-contributor", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museContributorEfforts,
			Images:    true,
		},
		"muse-spark-1.1": {
			ID:        "muse-spark-1.1",
			Context:   model.ContextWindow("muse-spark-1.1", 1048576, overrides),
			MaxOutput: 131072,
			Efforts:   museContributorEfforts,
			Images:    true,
		},
	}
}

func mergeKnownModels(listed []model.Model, overrides map[string]int) []model.Model {
	known := knownModels(overrides)
	indexByID := make(map[string]int, len(listed))
	out := make([]model.Model, 0, len(listed)+len(seededOrder))
	for _, item := range listed {
		item.ToolChoice = false
		item.Images = true
		if seed, ok := known[item.ID]; ok {
			item.Context = seed.Context
			item.MaxOutput = seed.MaxOutput
			item.Efforts = seed.Efforts
		}
		indexByID[item.ID] = len(out)
		out = append(out, item)
	}
	for _, id := range seededOrder {
		if _, exists := indexByID[id]; !exists {
			out = append(out, known[id])
		}
	}
	return out
}
