package config

import (
	"cmp"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/decide"
)

func (c Config) SmolTier(signedIn []string) []string {
	role, _ := c.ResolvePresetRole("smol", signedIn...)
	if c.Preset == "" {
		role.Fallbacks = collectRoleFallbacks(orderPresetProviders(signedIn), "smol", "")
	}
	available := make(map[string]bool, len(signedIn))
	for _, id := range signedIn {
		id = strings.ToLower(id)
		vendor, _ := decide.LookupVendor(id)
		available[id] = !vendor.DecisionsOnly
	}
	seen := make(map[string]bool)
	tier := make([]string, 0, len(role.Fallbacks)+1)
	add := func(id string) {
		key := strings.ToLower(id)
		provider, _, ok := strings.Cut(key, "/")
		if ok && available[provider] && !seen[key] {
			tier = append(tier, id)
			seen[key] = true
		}
	}
	add(cmp.Or(c.Roles.Smol, role.Model))
	for _, id := range role.Fallbacks {
		add(id)
	}
	return tier
}
