package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
)

func TestSuggestionsThroughTheAPI(t *testing.T) {
	s := newServerWithWorkflows(t, map[string]string{"menu": `name: Menu
steps:
  - {id: write, type: agent, harness: stub, prompt: Write a menu}
  - {id: approve, type: handoff, message: Read it, revise: write}
`})
	h := s.Handler()
	settings := telemetrySettings(t, h)
	path := filepath.Join(config.Expand(settings.Sources[0].Path), "workflows", "menu.yaml")
	// Only a review is sent the authoring guide's file tags.
	settings.Harnesses = map[string]config.Harness{"stub": {Command: []string{"sh", "-c", `
if grep -q '<file path='; then
  printf '{"suggestions":[{"title":"Be brief","reason":"It is lasting.","quote":"Keep menus short","edits":[{"file":"%s","old":"Write a menu","new":"Write a short menu"}]}]}' "$1"
else echo done; fi`, "stub", path}}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)

	base := startRunPath(t, h, `{"source":"src","name":"menu"}`)
	is := func(want engine.Status) func(engine.Run) bool {
		return func(r engine.Run) bool { return r.Status == want }
	}
	waitForRun(t, h, base, is(engine.Waiting))
	testAPI(t, h, "POST", base+"/suggestions", nil, 400)
	testAPI(t, h, "POST", base+"/steps/approve/revise", map[string]string{"text": "Keep menus short"}, 200)
	waitForRun(t, h, base, is(engine.Waiting))
	testAPI(t, h, "POST", base+"/steps/approve/approve", map[string]string{}, 200)
	run := waitForRun(t, h, base, func(r engine.Run) bool { return r.Review != nil && r.Review.Status != engine.Running })
	if len(run.Review.Suggestions) != 1 {
		t.Fatalf("review = %+v", run.Review)
	}
	if got := decodeAPI[struct{ Requests int }](t, testAPI(t, h, "GET", base, nil, 200)); got.Requests != 1 {
		t.Errorf("requests = %d", got.Requests)
	}
	testAPI(t, h, "POST", base+"/suggestions/nope/apply", nil, 404)
	one := base + "/suggestions/" + run.Review.Suggestions[0].ID
	testAPI(t, h, "POST", one+"/apply", nil, 200)
	testAPI(t, h, "POST", one+"/dismiss", nil, 400)
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "Write a short menu") {
		t.Errorf("workflow = %s, %v", b, err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if b := testAPI(t, h, "POST", base+"/suggestions", nil, 400); !strings.Contains(string(b), "no longer in your library") {
		t.Errorf("error = %s", b)
	}
	if _, _, err := s.LibraryWorkflow(improveID); err == nil || !strings.Contains(err.Error(), "built into") {
		t.Errorf("error = %v", err)
	}
}
