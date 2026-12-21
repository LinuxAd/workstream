package engine

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/harness"
)

func TestYoloWaitingHandoff(t *testing.T) {
	f := start(t, `
steps:
  - id: review
    type: handoff
    message: Pick a colour
    fields: [{id: colour, label: Colour, type: select, options: [red, blue], required: true}]
`, func(_ context.Context, _ int, req harness.Request) (string, error) {
		if req.Permissions != "read" {
			t.Errorf("decision permissions = %q", req.Permissions)
		}
		return `{"action":"approve","comment":"Blue fits","fields":{"colour":"blue"}}`, nil
	})
	f.wait(Waiting)
	if err := f.e.EnableYolo("r"); err != nil {
		t.Fatal(err)
	}
	r := f.wait(Succeeded)
	if !r.Yolo || r.Steps["review"].Fields["colour"] != "blue" || r.Steps["review"].DecidedBy != "agent" {
		t.Fatalf("unexpected run: %+v", r)
	}
	if got := r.Steps["review"].current().Usage; got != testUsage {
		t.Errorf("decision usage = %+v", got)
	}
}

func TestYoloQuestion(t *testing.T) {
	f := start(t, `
steps:
  - {id: work, type: agent, prompt: Work}
`, func(_ context.Context, n int, _ harness.Request) (string, error) {
		switch n {
		case 1:
			return "NEEDS HUMAN: Which colour?", nil
		case 2:
			return `{"action":"answer","comment":"blue"}`, nil
		default:
			return "done", nil
		}
	})
	f.wait(Waiting)
	if err := f.e.EnableYolo("r"); err != nil {
		t.Fatal(err)
	}
	r := f.wait(Succeeded)
	if len(r.Steps["work"].Attempts) != 3 || r.Steps["work"].Output != "done" {
		t.Fatalf("unexpected step: %+v", r.Steps["work"])
	}
}

func TestYoloInvalidDecisionFails(t *testing.T) {
	f := start(t, `
steps:
  - {id: review, type: handoff, message: Review}
`, func(_ context.Context, _ int, _ harness.Request) (string, error) { return "not JSON", nil })
	f.wait(Waiting)
	if err := f.e.EnableYolo("r"); err != nil {
		t.Fatal(err)
	}
	r := f.wait(Failed)
	if !strings.Contains(r.Steps["review"].Error, "decision") {
		t.Fatal(r.Steps["review"].Error)
	}
}

func TestYoloAttemptRecordsModels(t *testing.T) {
	f := start(t, `
steps:
  - {id: review, type: handoff, message: Review}
`, func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return `{"action":"approve","comment":"Fine"}`, nil
	})
	f.h.model = "vendor/served"
	f.wait(Waiting)
	f.must(f.e.EnableYolo("r"))
	if a := f.wait(Succeeded).Steps["review"].Attempts[0]; !slices.Equal(a.Models, []string{"vendor/served"}) {
		t.Errorf("models = %v", a.Models)
	}
}
