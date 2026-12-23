package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContextPaths(t *testing.T) {
	parse := func(path string) []Issue {
		_, issues := Parse([]byte("name: x\ncontext: [\"" + path + "\"]\nsteps:\n  - {id: a, type: agent, prompt: hi}\n"))
		return issues
	}
	for _, ok := range []string{"~/a.md", "/tmp/a.md"} {
		if issues := parse(ok); len(issues) != 0 {
			t.Errorf("%s: %v", ok, issues)
		}
	}
	for _, bad := range []string{"a.md", "../a.md", "~other/a.md", ""} {
		if issues := parse(bad); len(issues) != 1 {
			t.Errorf("%q: want one issue, got %v", bad, issues)
		}
	}
}

func TestStepContextPaths(t *testing.T) {
	parse := func(spec string) (*Workflow, []Issue) {
		return Parse([]byte("name: x\nsteps:\n  - {id: a, type: agent, prompt: hi, " + spec + "}\n"))
	}
	if _, issues := parse(`context: ["~/a.md", "/tmp/b.md", "stages/01/notes.md"]`); len(issues) != 0 {
		t.Errorf("valid mixed step context: %v", issues)
	}
	w, issues := parse(`context: []`)
	if len(issues) != 0 {
		t.Fatalf("empty step context: %v", issues)
	}
	if w.Step("a").Context == nil || len(w.Step("a").Context) != 0 {
		t.Errorf("context: [] should be non-nil empty slice, got %#v", w.Step("a").Context)
	}
	for _, bad := range []string{"", "   ", "../outside.md", "a/../../outside.md", ".git/config", ".git"} {
		if _, issues := parse(`context: ["` + bad + `"]`); len(issues) != 1 {
			t.Errorf("%q: want one issue, got %v", bad, issues)
		}
	}
	if err := ValidateWorkingPath("notes/a.md"); err != nil {
		t.Errorf("ValidateWorkingPath(notes/a.md): %v", err)
	}
	if !IsFactoryPath("~/a.md") || !IsFactoryPath("/abs/a.md") || IsFactoryPath("rel/a.md") {
		t.Errorf("IsFactoryPath returned unexpected result")
	}
}

func TestLoadContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(name, text string) string {
		p := filepath.Join(home, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	full := write("full.md", "from the full path")
	write("home.md", "from home")

	got, err := LoadContext([]string{full, "~/home.md"})
	if err != nil || len(got) != 2 || got[0].Text != "from the full path" || got[1] != (ContextFile{Path: "~/home.md", Text: "from home"}) {
		t.Fatalf("got %v, %v", got, err)
	}

	big := write("big.md", strings.Repeat("a", ContextLimit/2+1))
	for name, paths := range map[string][]string{
		"missing":   {"~/nope.md"},
		"folder":    {home},
		"binary":    {write("bin", "\xff\xfe")},
		"too large": {big, big},
	} {
		if _, err := LoadContext(paths); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestContextOverdue(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for text, want := range map[string]string{
		"---\nas_of: 2026-12-01\nreview_by: 2026-12-21\n---\nbody": "2026-12-21",
		"---\nreview_by: 2026-12-22\n---\nbody":                    "",
		"review_by: 2020-01-01":                                    "",
		"---\ntitle: x\n---\nreview_by: 2020-01-01":                "",
	} {
		if got := (ContextFile{Text: text}).Overdue(now); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}
