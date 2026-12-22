package engine

import (
	"context"
	"errors"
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
	s := r.Steps["review"]
	if !strings.Contains(s.Error, "decision") || len(s.Attempts) != 2 || s.YoloDecisions != 1 {
		t.Fatalf("unexpected step: %+v", s)
	}
}

func TestParseYoloDecision(t *testing.T) {
	for _, output := range []string{
		`{"action":"approve","comment":"ok","fields":{"flag":true,"n":2},"extra":1}`,
		"```json\n{\"action\":\"approve\",\"comment\":\"ok\",\"fields\":{\"flag\":true,\"n\":2}}\n```",
		`I weighed {this}. {"note":1} {"action":"approve","comment":"ok","fields":{"flag":"true","n":"2"}} Done.`,
	} {
		d, err := parseYoloDecision(output)
		if err != nil || d.Action != "approve" || d.Comment != "ok" || d.Fields["flag"] != "true" || d.Fields["n"] != "2" {
			t.Errorf("parse %q = %+v, %v", output, d, err)
		}
	}
	for _, output := range []string{"not JSON", `{"comment":"ok"}`, `{"action":"approve","comment":" "}`, `{"action":"approve","comment":"ok","fields":{"a":[]}}`} {
		if _, err := parseYoloDecision(output); err == nil {
			t.Errorf("parse %q succeeded", output)
		}
	}
}

func TestYoloRetriesUnusableDecision(t *testing.T) {
	for name, bad := range map[string]string{
		"JSON":    "not JSON",
		"comment": `{"action":"approve","comment":""}`,
		"action":  `{"action":"revise","comment":"Again"}`,
		"values":  `{"action":"approve","comment":"Fine","fields":{"colour":"green"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := start(t, `
steps:
  - id: review
    type: handoff
    message: Pick a colour
    fields: [{id: colour, label: Colour, type: select, options: [red, blue], required: true}]
`, func(_ context.Context, n int, req harness.Request) (string, error) {
				if n == 1 {
					return bad, nil
				}
				for _, want := range []string{"Pick a colour", bad, "history", "Problem: ", "Valid actions for this step: approve, fail"} {
					if !strings.Contains(req.Prompt, want) {
						t.Errorf("retry prompt lacks %q:\n%s", want, req.Prompt)
					}
				}
				return `{"action":"approve","comment":"Blue","fields":{"colour":"blue"}}`, nil
			})
			f.wait(Waiting)
			f.must(f.e.EnableYolo("r"))
			s := f.wait(Succeeded).Steps["review"]
			if len(s.Attempts) != 2 || s.Attempts[0].Status != Failed || s.Attempts[0].Error == "" || s.YoloDecisions != 1 {
				t.Fatalf("unexpected step: %+v", s)
			}
		})
	}
}

func TestYoloDoesNotRetryFailOrHarnessError(t *testing.T) {
	for name, fn := range map[string]func() (string, error){
		"fail":    func() (string, error) { return `{"action":"fail","comment":"Needs a person"}`, nil },
		"harness": func() (string, error) { return "", errors.New("broke") },
	} {
		t.Run(name, func(t *testing.T) {
			f := start(t, `
steps:
  - {id: review, type: handoff, message: Review}
`, func(context.Context, int, harness.Request) (string, error) { return fn() })
			f.wait(Waiting)
			f.must(f.e.EnableYolo("r"))
			if s := f.wait(Failed).Steps["review"]; len(s.Attempts) != 1 {
				t.Fatalf("attempts = %d", len(s.Attempts))
			}
		})
	}
}

func TestYoloPromptOffersOnlyValidActions(t *testing.T) {
	f := start(t, `
steps:
  - {id: work, type: agent, prompt: Work}
  - {id: review, type: handoff, message: Review, needs: [work]}
`, func(_ context.Context, n int, req harness.Request) (string, error) {
		switch n {
		case 1:
			return "NEEDS HUMAN: Which colour?", nil
		case 2:
			if !strings.Contains(req.Prompt, `"action":"answer|fail"`) || strings.Contains(req.Prompt, "approve|") {
				t.Errorf("question prompt:\n%s", req.Prompt)
			}
			return `{"action":"answer","comment":"blue"}`, nil
		case 3:
			return "done", nil
		default:
			if !strings.Contains(req.Prompt, `"action":"approve|fail"`) {
				t.Errorf("handoff prompt:\n%s", req.Prompt)
			}
			return `{"action":"approve","comment":"Fine"}`, nil
		}
	})
	f.wait(Waiting)
	f.must(f.e.EnableYolo("r"))
	f.wait(Succeeded)
}

func TestYoloDecisionAgent(t *testing.T) {
	f := start(t, `
steps:
  - {id: review, type: handoff, message: Review}
`, func(_ context.Context, _ int, req harness.Request) (string, error) {
		if req.Model != "cheap" {
			t.Errorf("decision model = %q", req.Model)
		}
		return `{"action":"approve","comment":"Fine"}`, nil
	})
	f.wait(Waiting)
	f.e.opt.DecisionAgent = func() (string, string) { return "", "cheap" }
	f.must(f.e.EnableYolo("r"))
	if a := f.wait(Succeeded).Steps["review"].Attempts[0]; a.Harness != "claude" || a.Model != "cheap" {
		t.Errorf("agent = %s %s", a.Harness, a.Model)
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
