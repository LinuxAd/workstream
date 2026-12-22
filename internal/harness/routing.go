package harness

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// splitTier separates a cost tier from an OpenRouter router's name, as in
// "openrouter/auto-code@low". The notation is Workstream's own: Pi would send
// the whole name to OpenRouter. Names from other providers are left alone.
func splitTier(model string) (name, tier string, err error) {
	name, tier, found := strings.Cut(model, "@")
	switch {
	case !found || !strings.HasPrefix(model, "openrouter/"):
		return model, "", nil
	case name != "openrouter/auto-code" && name != "openrouter/auto":
		return "", "", fmt.Errorf("%s has no cost tiers. Only openrouter/auto-code and openrouter/auto do", name)
	case !slices.Contains([]string{"low", "medium", "high"}, tier):
		return "", "", fmt.Errorf("%q is not a cost tier. Use %s with @low, @medium or @high", tier, name)
	}
	return name, tier, nil
}

// costTierExtension writes a Pi extension that adds the tier to each request,
// as Pi has no setting for it. OpenRouter reads it under the id "auto-router"
// for both routers, and ignores it under any other.
func costTierExtension(tier string) (path string, remove func(), err error) {
	f, err := os.CreateTemp("", "workstream-cost-tier-*.js")
	if err != nil {
		return "", nil, err
	}
	remove = func() { os.Remove(f.Name()) }
	_, err = fmt.Fprintf(f, `export default (pi) => pi.on("before_provider_request", (event) => ({
	...event.payload,
	plugins: [...(event.payload.plugins ?? []), { id: "auto-router", cost_tier: %q }],
}));
`, tier)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		remove()
		return "", nil, err
	}
	return f.Name(), remove, nil
}
