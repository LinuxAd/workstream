package server

import (
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/config"
)

func TestDraftAgentChoiceOnRetry(t *testing.T) {
	h, _ := newServer(t)
	settings := telemetrySettings(t, h)
	settings.DefaultHarness = "draft-default"
	settings.DefaultModel = "economy"
	// Record the first choice and force a retry. Only the same harness and
	// model on the second call can produce a valid workflow naming them.
	command := func(name string) config.Harness {
		return config.Harness{Command: []string{"sh", "-c", `
choice="$1/$2"
if [ ! -e attempted ]; then printf '%s' "$choice" > attempted; echo invalid
elif [ "$(cat attempted)" != "$choice" ]; then echo invalid
else printf 'name: %s\nsteps: [{id: ok, type: handoff}]\n' "$choice"; fi`, "draft-test", name, "{{model}}"}}
	}
	settings.Harnesses = map[string]config.Harness{
		"draft-default": command("draft-default"),
		"draft-other":   command("draft-other"),
	}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	for _, tc := range []struct {
		name string
		in   map[string]string
		want string
	}{
		{"omitted fields", map[string]string{}, "draft-default/economy"},
		{"model only", map[string]string{"model": "fast"}, "draft-default/fast"},
		{"explicit default harness", map[string]string{"harness": "draft-default"}, "draft-default/economy"},
		{"revision with both overrides", map[string]string{
			"current": "name: Existing\nsteps: [{id: ok, type: handoff}]\n",
			"harness": " draft-other ", "model": " quality ",
		}, "draft-other/quality"},
		{"non-default harness with blank model", map[string]string{"harness": "draft-other", "model": " "}, "draft-other/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in["request"] = "Make a workflow"
			draft := decodeAPI[struct {
				YAML   string
				Issues []any
			}](t, testAPI(t, h, "POST", "/api/draft", tc.in, 200))
			if len(draft.Issues) != 0 || draft.YAML != "name: "+tc.want+"\nsteps: [{id: ok, type: handoff}]\n" {
				t.Fatalf("unexpected draft: %+v", draft)
			}
		})
	}
}

func TestDraftRejectsUnknownHarness(t *testing.T) {
	h, _ := newServer(t)
	body := testAPI(t, h, "POST", "/api/draft", map[string]string{"request": "Make a workflow", "harness": "not-configured"}, 400)
	if !strings.Contains(string(body), "There is no harness called") || !strings.Contains(string(body), "not-configured") {
		t.Fatalf("unexpected error: %s", body)
	}
}

func TestDraftUsesTheFirstRung(t *testing.T) {
	h, _ := newServer(t)
	settings := telemetrySettings(t, h)
	settings.DefaultModel = "ladder"
	in := map[string]string{"request": "Make a workflow"}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	if body := testAPI(t, h, "POST", "/api/draft", in, 400); !strings.Contains(string(body), "model ladder is empty") {
		t.Fatalf("unexpected error: %s", body)
	}
	settings.Harnesses = map[string]config.Harness{
		"rung": {Command: []string{"sh", "-c", `printf 'name: %s\nsteps: [{id: ok, type: handoff}]\n' "$1"`, "draft-test", "{{model}}"}},
	}
	settings.Ladder = []config.Rung{{Harness: "rung", Model: "cheap"}, {Harness: "rung", Model: "dear"}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	draft := decodeAPI[struct{ YAML string }](t, testAPI(t, h, "POST", "/api/draft", in, 200))
	if draft.YAML != "name: cheap\nsteps: [{id: ok, type: handoff}]\n" {
		t.Fatalf("unexpected draft: %+v", draft)
	}
}
