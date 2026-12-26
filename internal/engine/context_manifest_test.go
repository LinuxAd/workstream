package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
)

func parse(t *testing.T, src string) *workflow.Workflow {
	t.Helper()
	w, issues := workflow.Parse([]byte("name: T\n" + src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	return w
}

// checkBytes checks that an attempt's account covers exactly what was sent.
func checkBytes(t *testing.T, a Attempt, req harness.Request) {
	t.Helper()
	if a.Context == nil {
		t.Fatal("no context recorded")
	}
	sum := 0
	for _, s := range a.Context.Sources {
		sum += s.Bytes
	}
	if want := len(req.System) + len(req.Prompt); sum != want || a.Context.TotalBytes != want {
		t.Errorf("%s attempt: sources = %d bytes, total = %d, sent %d", a.Reason, sum, a.Context.TotalBytes, want)
	}
}

func kinds(m *ContextManifest) []string {
	var out []string
	for _, s := range m.Sources {
		out = append(out, s.Kind)
	}
	return out
}

func TestContextAccountsForEveryByteSent(t *testing.T) {
	for _, resumes := range []bool{true, false} {
		ws := newTestWS(t)
		mustWriteWS(t, ws.Path, "notes.md", "Some notés\n")
		f := newFixture(t, func(_ context.Context, n int, _ harness.Request) (string, error) {
			if n == 2 {
				return "", errors.New("lost the connection")
			}
			return "done", nil
		})
		f.h.resumes = resumes
		f.open()
		t.Cleanup(func() { f.e.Close() })
		w := parse(t, `
steps:
  - {id: a, type: agent, prompt: First, produces: [notes.md]}
  - {id: b, type: agent, prompt: Second, context: [notes.md], do_not_load: [secret.md]}
  - {id: c, type: agent, prompt: Third, session: a}
`)
		f.must(f.e.Start("r", "T", "s/t", w, nil, ws))
		f.wait(Failed)
		f.must(f.e.Rerun("r", "b", true, "Try again"))
		got := f.wait(Succeeded)
		b := got.Steps["b"].Attempts
		for i, a := range []Attempt{got.Steps["a"].Attempts[0], b[0], b[1], got.Steps["c"].Attempts[0]} {
			checkBytes(t, a, f.h.requests[i])
		}
		if k := kinds(b[0].Context); !slices.Equal(k, []string{"system", "working", "handover", "suffix", "prompt"}) {
			t.Errorf("kinds = %v", k)
		}
		if k := kinds(b[1].Context); !slices.Contains(k, kindFollowUp) {
			t.Errorf("continued kinds = %v", k)
		}
	}
}

func TestContextBudgetFailStopsBeforeTheAgent(t *testing.T) {
	f := startLadder(t, rungs("weak", "strong"), `
steps:
  - {id: work, type: agent, prompt: "`+strings.Repeat("long ", 2000)+`", context_budget: 1000, budget_action: fail}
`, echo)
	check := func(attempts int) {
		t.Helper()
		s := f.wait(Failed).Steps["work"]
		if len(s.Attempts) != attempts || s.Rung != 0 || len(f.h.requests) != 0 {
			t.Fatalf("attempts = %d, rung = %d, calls = %d", len(s.Attempts), s.Rung, len(f.h.requests))
		}
		if !strings.Contains(s.Error, "over its budget of 1000") || !strings.Contains(s.Error, "prompt (prompt): 2") {
			t.Errorf("error = %q", s.Error)
		}
		if a := s.Attempts[attempts-1]; a.Context == nil || !a.Context.OverBudget {
			t.Errorf("context = %+v", a.Context)
		}
	}
	check(1)
	requireErrorEvent(t, f.fixture, "work", "over its budget")
	if sc := scores(f.fixture); len(sc) != 0 {
		t.Errorf("scores = %+v", sc)
	}
	f.must(f.e.Rerun("r", "work", true, ""))
	check(2)
}

func TestContextBudgetWarnCarriesOn(t *testing.T) {
	f := start(t, "steps:\n  - {id: work, type: agent, prompt: Work, context_budget: 10}\n", echo)
	got := f.wait(Succeeded)
	if !got.Steps["work"].Attempts[0].Context.OverBudget {
		t.Error("not marked as over budget")
	}
	events, err := f.e.Events("r", "work", 0)
	f.must(err)
	if len(events) == 0 || !strings.Contains(string(events[0]), "over its budget of 10") {
		t.Errorf("events = %s", events)
	}
}

func TestContextBudgetDoesNotBlockAFix(t *testing.T) {
	budget := EstimateTokens(systemPrompt) + 200
	f := newFixture(t, func(_ context.Context, n int, _ harness.Request) (string, error) {
		return strings.Repeat("output ", 3000), nil
	})
	f.h.resumes = false
	f.open()
	t.Cleanup(func() { f.e.Close() })
	w := parse(t, `
steps:
  - {id: work, type: agent, prompt: Work, budget_action: fail}
  - {id: check, type: shell, run: "test -f tried || { touch tried; exit 1; }", on_fail: {retry: work}}
`)
	w.Steps[0].ContextBudget = budget
	f.must(f.e.Start("r", "T", "s/t", w, nil, newTestWS(t)))
	c := f.wait(Succeeded).Steps["work"].Attempts[1].Context
	if c.OverBudget || c.TotalTokens <= budget || c.CountedTokens > budget {
		t.Errorf("total = %d, counted = %d, budget = %d", c.TotalTokens, c.CountedTokens, budget)
	}
}

// reader is a harness that reports file reads as Claude Code and Pi do.
type reader struct {
	scripted
	paths []string
}

func (h *reader) Run(ctx context.Context, req harness.Request, emit func(harness.Event)) (harness.Result, error) {
	for i, p := range h.paths {
		emit(harness.Event{Kind: harness.KindTool, Tool: []string{"Read", "read"}[i%2], Detail: `{"` + []string{"file_path", "path"}[i%2] + `": "` + p + `"}`})
	}
	emit(harness.Event{Kind: harness.KindTool, Tool: "Grep", Detail: `{"path": "searched"}`})
	return h.scripted.Run(ctx, req, emit)
}

func TestContextRecordsWhatWasRead(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	mustWriteWS(t, real, "in/a.md", "a\n")
	mustWriteWS(t, real, "out.md", "x\n")
	for name, c := range map[string]struct {
		step                string
		outOfScope, blocked []string
	}{
		"scoped":   {"context: [in/a.md], produces: [out.md], do_not_load: [private/]", []string{"other.md", "private/x.md"}, []string{"private/x.md"}},
		"unscoped": {"produces: [out.md], do_not_load: [private/]", nil, []string{"private/x.md"}},
	} {
		t.Run(name, func(t *testing.T) {
			ws := newTestWS(t)
			ws.Path = link
			f := newFixture(t, nil)
			h := &reader{scripted: scripted{fn: echo}, paths: []string{filepath.Join(real, "in/a.md"), "out.md", "./other.md", "private/x.md", "other.md"}}
			f.open()
			t.Cleanup(func() { f.e.Close() })
			f.e.opt.Harness = func(string) (harness.Harness, error) { return h, nil }
			f.must(f.e.Start("r", "T", "s/t", parse(t, "steps:\n  - {id: work, type: agent, prompt: Work, "+c.step+"}\n"), nil, ws))
			m := f.wait(Succeeded).Steps["work"].Attempts[0].Context
			if want := []string{"in/a.md", "out.md", "other.md", "private/x.md"}; !slices.Equal(m.ActualRead, want) {
				t.Errorf("read = %v, want %v", m.ActualRead, want)
			}
			if !slices.Equal(m.OutOfScope, c.outOfScope) || !slices.Equal(m.ForbiddenHit, c.blocked) {
				t.Errorf("out of scope = %v, forbidden = %v", m.OutOfScope, m.ForbiddenHit)
			}
		})
	}
}

func TestMatchPathRule(t *testing.T) {
	for _, c := range []struct {
		path, rule string
		want       bool
	}{
		{"a/b.md", "a/b.md", true},
		{"a/b.md", "a", true},
		{"a/b.md", "a/", true},
		{"ab/c.md", "a", false},
		{"a/b.md", "a/*.md", true},
		{"a/b/c.md", "a/*.md", false},
		{"a/b.md", "./", true},
		{"/etc/hosts", "./", false},
		{"a", "", false},
	} {
		if got := matchPathRule(c.path, c.rule); got != c.want {
			t.Errorf("matchPathRule(%q, %q) = %v", c.path, c.rule, got)
		}
	}
}
