package musecode

import model "github.com/gosuda/dalgona/llm"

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

var modelLimits = map[string]struct {
	maxOutput int
	efforts   []string
}{
	"muse-spark-1.3":                   {131072, museFullEfforts},
	"muse-spark-1.3-contributor":       {131072, museContributorEfforts},
	"muse-wonder-1.0":                  {131072, museFullEfforts},
	"muse-wonder-1.0-contributor":      {131072, museFullEfforts},
	"muse-wonder-full-1.0":             {131072, museFullEfforts},
	"muse-wonder-full-1.0-contributor": {131072, museFullEfforts},
	"muse-ember-1.0":                   {524288, museFullEfforts},
	"muse-ember-1.1":                   {524288, museFullEfforts},
	"muse-spark-1.2":                   {131072, museContributorEfforts},
	"muse-spark-1.2-contributor":       {131072, museContributorEfforts},
	"muse-spark-1.1":                   {131072, museContributorEfforts},
}

func mergeKnownModels(listed []model.Model, overrides map[string]int) []model.Model {
	out := make([]model.Model, len(listed), len(listed)+len(seededOrder))
	seen := make(map[string]struct{}, len(listed))
	for i, item := range listed {
		out[i] = item
		seen[item.ID] = struct{}{}
	}
	for _, id := range seededOrder {
		if _, exists := seen[id]; !exists {
			out = append(out, model.Model{ID: id})
		}
	}
	for i := range out {
		item := &out[i]
		item.ToolChoice = false
		item.Images = true
		if limits, ok := modelLimits[item.ID]; ok {
			item.Context = model.ContextWindow(item.ID, 1048576, overrides)
			item.MaxOutput = limits.maxOutput
			item.Efforts = limits.efforts
		}
	}
	return out
}
