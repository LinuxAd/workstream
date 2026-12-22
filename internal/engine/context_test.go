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
