package orchestrate

import (
	"embed"
	"fmt"
	"slices"
)

//go:embed recipes/boost.star recipes/teamwork.star recipes/swarm.star
var embeddedRecipes embed.FS

var builtinRecipeNames = []string{"boost", "teamwork", "swarm"}

func BuiltinRecipes() []string {
	return slices.Clone(builtinRecipeNames)
}

func RecipeSource(name string) ([]byte, error) {
	if !slices.Contains(builtinRecipeNames, name) {
		return nil, fmt.Errorf("orchestrate: unknown built-in recipe %q", name)
	}
	return embeddedRecipes.ReadFile("recipes/" + name + ".star")
}
