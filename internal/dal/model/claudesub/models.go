package claudesub

import "github.com/gosuda/dalgona/dal/model"

type modelSeed struct {
	id        string
	context   int
	maxOutput int
	efforts   []string
}

var (
	effortsWithXHigh = []string{"low", "medium", "high", "xhigh", "max"}
	effortsAdaptive  = []string{"low", "medium", "high", "max"}
)

var staticModels = []modelSeed{
	{id: "claude-opus-4-7", context: 1000000, maxOutput: 128000, efforts: effortsWithXHigh},
	{id: "claude-opus-4-6", context: 1000000, maxOutput: 128000, efforts: effortsAdaptive},
	{id: "claude-sonnet-4-6", context: 1000000, maxOutput: 64000, efforts: effortsAdaptive},
	{id: "claude-haiku-4-5", context: 200000, maxOutput: 64000},
	{id: "claude-opus-5-5", context: 1000000, maxOutput: 128000, efforts: effortsWithXHigh},
	{id: "claude-sonnet-5-5", context: 1000000, maxOutput: 64000, efforts: effortsWithXHigh},
	{id: "claude-haiku-5-5", context: 200000, maxOutput: 64000, efforts: effortsWithXHigh},
	{id: "claude-fable-5-1", context: 1000000, maxOutput: 128000, efforts: effortsWithXHigh},
}

func listModels(overrides map[string]int) []model.Model {
	out := make([]model.Model, len(staticModels))
	for i, seed := range staticModels {
		out[i] = model.Model{
			ID:         seed.id,
			Context:    model.ContextWindow(seed.id, seed.context, overrides),
			MaxOutput:  seed.maxOutput,
			Efforts:    seed.efforts,
			ToolChoice: true,
			Images:     true,
		}
	}
	return out
}
