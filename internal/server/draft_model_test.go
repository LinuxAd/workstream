package server

import (
	"testing"

	"github.com/LinuxAd/workstream/internal/config"
)

func TestDraftUsesDefaultModelOnRetry(t *testing.T) {
	h, _ := newServer(t)
	settings := telemetrySettings(t, h)
	settings.DefaultHarness = "draft-test"
	settings.DefaultModel = "economy"
	// The first response forces validation to retry. The second is valid only
	// if both requests used the configured model.
	settings.Harnesses = map[string]config.Harness{"draft-test": {Command: []string{"sh", "-c", `
if [ "$1" != economy ]; then printf 'wrong model: %s' "$1" > failed; fi
if [ ! -e attempted ]; then touch attempted; echo invalid
elif [ -e failed ]; then echo invalid
else printf 'name: Draft\nsteps: [{id: ok, type: handoff}]\n'; fi`, "draft-test", "{{model}}"}}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	draft := decodeAPI[struct {
		YAML   string
		Issues []any
	}](t, testAPI(t, h, "POST", "/api/draft", map[string]string{"request": "Make a workflow"}, 200))
	if len(draft.Issues) != 0 || draft.YAML != "name: Draft\nsteps: [{id: ok, type: handoff}]\n" {
		t.Fatalf("unexpected draft: %+v", draft)
	}
}
