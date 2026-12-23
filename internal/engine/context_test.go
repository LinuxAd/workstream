package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/harness"
)

func TestContextFiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "about.md")
	write := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("---\nreview_by: 2020-01-01\n---\nLikes short answers.")

	var prompts []string
	f := start(t, `
context: ["`+file+`"]
steps:
  - {id: draft, type: agent, prompt: Draft it}
  - {id: shell, type: shell, run: "true"}
  - {id: ok, type: handoff, revise: draft}
  - {id: more, type: agent, session: draft, prompt: Carry on}
`, func(_ context.Context, _ int, req harness.Request) (string, error) {
		prompts = append(prompts, req.Prompt)
		return "done", nil
	})
	f.wait(Waiting)
	// Editing the file changes later runs, not this one.
	write("Changed.")
	f.must(f.e.Approve("r", "ok", "", nil))
	f.wait(Succeeded)

	if !strings.Contains(prompts[0], "Likes short answers.") || !strings.Contains(prompts[0], "Draft it") {
		t.Errorf("first prompt:\n%s", prompts[0])
	}
	// A forked conversation already has the files.
	if strings.Contains(prompts[1], "<context") {
		t.Errorf("forked prompt repeats the context:\n%s", prompts[1])
	}
	r := f.run()
	if len(r.Context) != 1 || !strings.Contains(r.Context[0].Text, "Likes short answers.") {
		t.Errorf("run context: %v", r.Context)
	}
	events, err := f.e.Events("r", "draft", 0)
	f.must(err)
	if len(events) == 0 || !strings.Contains(string(events[0]), "was due for review on 2020-01-01") {
		t.Errorf("events: %v", events)
	}
}

func TestPerStepContextHandoverAndDoNotLoad(t *testing.T) {
	dir := t.TempDir()
	wfFile := filepath.Join(dir, "workflow.md")
	stepFile := filepath.Join(dir, "step.md")
	if err := os.WriteFile(wfFile, []byte("Workflow reference."), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stepFile, []byte("---\nreview_by: 2020-01-01\n---\nStep reference."), 0o600); err != nil {
		t.Fatal(err)
	}

	var prompts []string
	var wsPath string
	f := start(t, `
context: ["`+wfFile+`"]
steps:
  - id: inherit
    type: agent
    prompt: Inherit task
  - id: empty
    type: agent
    context: []
    handover: none
    prompt: Empty task
  - id: scoped
    type: agent
    context: ["`+stepFile+`", "notes/working.md"]
    do_not_load: ["secrets.md", "archive/old.md"]
    handover: none
    prompt: "Scoped task using {{steps.empty.output}}"
`, func(_ context.Context, _ int, req harness.Request) (string, error) {
		prompts = append(prompts, req.Prompt)
		if len(prompts) == 2 {
			// Simulate step 2 writing a working file before step 3 runs.
			wsPath = req.Dir
			p := filepath.Join(wsPath, "notes", "working.md")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return "", err
			}
			if err := os.WriteFile(p, []byte("Working notes from step 2."), 0o600); err != nil {
				return "", err
			}
			return "output-from-empty", nil
		}
		return "output-from-step", nil
	})
	f.wait(Succeeded)

	if len(prompts) != 3 {
		t.Fatalf("got %d prompts, want 3", len(prompts))
	}

	// Step 1 inherits legacy workflow context format without kind attribute or stepFile.
	if !strings.Contains(prompts[0], `<context file="`+wfFile+`">`) {
		t.Errorf("inherit prompt missing legacy context tag:\n%s", prompts[0])
	}
	if strings.Contains(prompts[0], "Step reference.") {
		t.Errorf("inherit prompt leaked step-private reference file:\n%s", prompts[0])
	}

	// Step 2 has context: [] and handover: none -> neither <context> nor <handover>.
	if strings.Contains(prompts[1], "<context") || strings.Contains(prompts[1], "<handover") {
		t.Errorf("empty prompt should have no context or handover:\n%s", prompts[1])
	}

	// Step 3 gets stepFile (reference), working.md (working), do_not_load,
	// no <handover>, and still renders {{steps.empty.output}}.
	p2 := prompts[2]
	if !strings.Contains(p2, `<context file="`+stepFile+`" kind="reference">`) || !strings.Contains(p2, "Step reference.") {
		t.Errorf("scoped prompt missing reference context:\n%s", p2)
	}
	if !strings.Contains(p2, `<context file="notes/working.md" kind="working">`) || !strings.Contains(p2, "Working notes from step 2.") {
		t.Errorf("scoped prompt missing working context:\n%s", p2)
	}
	if strings.Contains(p2, "Workflow reference.") {
		t.Errorf("scoped prompt leaked workflow context:\n%s", p2)
	}
	if !strings.Contains(p2, "Do NOT load or read: secrets.md, archive/old.md\n\n") {
		t.Errorf("scoped prompt missing do_not_load line:\n%s", p2)
	}
	if strings.Contains(p2, "<handover") {
		t.Errorf("scoped prompt should suppress handover:\n%s", p2)
	}
	if !strings.Contains(p2, "Scoped task using output-from-empty") {
		t.Errorf("scoped prompt did not render template reference:\n%s", p2)
	}

	// Overdue notice appears only on scoped, not on inherit or empty.
	inheritEvents, err := f.e.Events("r", "inherit", 0)
	f.must(err)
	for _, ev := range inheritEvents {
		if strings.Contains(string(ev), "was due for review") {
			t.Errorf("inherit step received overdue notice from unrelated step: %s", string(ev))
		}
	}
	scopedEvents, err := f.e.Events("r", "scoped", 0)
	f.must(err)
	var sawOverdue bool
	for _, ev := range scopedEvents {
		if strings.Contains(string(ev), stepFile) && strings.Contains(string(ev), "was due for review on 2020-01-01") {
			sawOverdue = true
		}
	}
	if !sawOverdue {
		t.Errorf("scoped step did not emit overdue notice for its factory file: %v", scopedEvents)
	}
}
