package agent

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
)

func TestCatalogIdentityDoesNotFoldDistinctModelNames(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]string{{"k", "K"}, {"s", "ſ"}, {"a", "а"}, {"é", "e\u0301"}, {"K", "k"}, {"i", "İ"}} {
		for position := range len("model") + 1 {
			prefix, suffix := "model"[:position], "model"[position:]
			listed, other := prefix+pair[0]+suffix, prefix+pair[1]+suffix
			models := []model.Model{{ID: listed, Efforts: []string{"high"}}}
			if choice, reason := effortChoice(models, "provider", other+":high"); reason == "" || choice.model != "" {
				t.Fatalf("%q resolved as %q with only %q listed", other, choice.id(), listed)
			}
			models = append(models, model.Model{ID: other, Efforts: []string{"low"}})
			if choice, reason := effortChoice(models, "provider", other+":low"); reason != "" || strings.TrimPrefix(choice.model, "provider/") != other {
				t.Fatalf("%q lost its own effort: %q, %s", other, choice.id(), reason)
			}
		}
	}
}
