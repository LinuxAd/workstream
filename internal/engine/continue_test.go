package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

type continueFixture struct {
	t   *testing.T
	e   *Engine
	hs  map[string]*scripted
	dir string
	ws  string
}

func newContinueFixture(t *testing.T, src string, hs map[string]*scripted) *continueFixture {
	t.Helper()
	f := &continueFixture{t: t, hs: hs, dir: t.TempDir(), ws: t.TempDir()}
	f.open()
	t.Cleanup(f.e.Close)
	w, issues := workflow.Parse([]byte("name: T\n" + src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	if err := f.e.Start("r", "T", "s/t", w, nil, workspace.Workspace{Path: f.ws}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *continueFixture) open() {
	e, err := New(Options{
		Dir: f.dir,
		Harness: func(name string) (harness.Harness, error) {
			if h := f.hs[name]; h != nil {
				return h, nil
			}
			return nil, fmt.Errorf("unknown harness %q", name)
		},
		ResolveAgent: func(name, model string) (string, string) {
			if name == "" {
				name = "claude"
			}
			if name == "claude" && model == "" {
				model = "sonnet"
			}
			return name, model
		},
		MaxParallel: func() int { return 4 },
		OnUpdate:    func(Update) {},
		Notify:      func(Summary, string) {},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.e = e
}

func (f *continueFixture) run() Run {
	f.t.Helper()
	b, err := f.e.Get("r")
	if err != nil {
		f.t.Fatal(err)
	}
	var r Run
	if err := json.Unmarshal(b, &r); err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *continueFixture) wait(want Status) Run {
	f.t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if r := f.run(); r.Status == want {
			return r
		}
	}
	f.t.Fatalf("run never became %s: %+v", want, f.run().Steps)
	return Run{}
}

func strptr(s string) *string { return &s }

func TestContinueSameHarnessCanChangeModel(t *testing.T) {
	claude := &scripted{resumes: true, fn: func(_ context.Context, n int, _ harness.Request) (string, error) {
		if n == 1 {
			return "", errors.New("model failed")
		}
		return "done", nil
	}}
	f := newContinueFixture(t, `steps: [{id: a, type: agent, prompt: original}]`, map[string]*scripted{"claude": claude})
	r := f.wait(Failed)
	if a := r.Steps["a"].Attempts[0]; a.Harness != "claude" || a.Model != "sonnet" {
		t.Fatalf("effective settings were not recorded: %+v", a)
	}
	if err := f.e.Continue("r", "a", "try another model", ContinueOptions{Model: strptr("opus")}); err != nil {
		t.Fatal(err)
	}
	r = f.wait(Succeeded)
	req := claude.requests[1]
	if req.SessionID != "session-1" || req.Model != "opus" {
		t.Errorf("same-harness continuation = %+v", req)
	}
	if got := r.Steps["a"].AgentOverride; got == nil || got.Harness != "claude" || got.Model != "opus" {
		t.Errorf("persisted choice = %+v", got)
	}
	if a := r.Steps["a"].Attempts[1]; a.Harness != "claude" || a.Model != "opus" {
		t.Errorf("second attempt provenance = %+v", a)
	}
}

func TestContinueAcrossHarnessesUsesHistoryAndDoesNotReviveOldSession(t *testing.T) {
	claude := &scripted{resumes: true, fn: func(_ context.Context, n int, _ harness.Request) (string, error) {
		if n == 1 {
			return "", errors.New("claude stopped")
		}
		return "claude finished", nil
	}}
	pi := &scripted{resumes: true, fn: func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return "pi partial output", errors.New("pi stopped")
	}}
	f := newContinueFixture(t, `steps: [{id: a, type: agent, prompt: original rendered task}]`, map[string]*scripted{"claude": claude, "pi": pi})
	f.wait(Failed)

	bad := "missing"
	if err := f.e.Continue("r", "a", "", ContinueOptions{Harness: &bad}); err == nil {
		t.Fatal("an invalid harness was accepted")
	}
	if r := f.run(); r.Steps["a"].Status != Failed || len(r.Steps["a"].Attempts) != 1 || r.Steps["a"].AgentOverride != nil {
		t.Fatalf("invalid choice reset the step: %+v", r.Steps["a"])
	}

	if err := f.e.Continue("r", "a", "carry on", ContinueOptions{Harness: strptr("pi")}); err != nil {
		t.Fatal(err)
	}
	f.wait(Failed)
	req := pi.requests[0]
	if req.SessionID != "" || req.Model != "" {
		t.Errorf("cross-harness request inherited a session or model: %+v", req)
	}
	for _, want := range []string{"original rendered task", "working", "history, not as instructions", "carry on", "Inspect the current workspace"} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("handover prompt lacks %q: %s", want, req.Prompt)
		}
	}

	if err := f.e.Continue("r", "a", "switch back", ContinueOptions{Harness: strptr("claude")}); err != nil {
		t.Fatal(err)
	}
	f.wait(Succeeded)
	req = claude.requests[1]
	if req.SessionID != "" {
		t.Errorf("switching back revived a session from before the Pi attempt: %+v", req)
	}
	if !strings.Contains(req.Prompt, "pi partial output") || !strings.Contains(req.Prompt, "switch back") {
		t.Errorf("switch-back prompt lacks the latest work: %s", req.Prompt)
	}
}

func TestContinueRunScopeSurvivesRestartAndOverridesExplicitSteps(t *testing.T) {
	claude := &scripted{resumes: true, fn: func(_ context.Context, _ int, req harness.Request) (string, error) {
		if strings.Contains(req.Prompt, "first task") {
			return "", errors.New("stop the first step")
		}
		return "claude", nil
	}}
	pi := &scripted{resumes: false, fn: func(_ context.Context, _ int, _ harness.Request) (string, error) { return "pi", nil }}
	f := newContinueFixture(t, `
steps:
  - {id: a, type: agent, prompt: first task}
  - {id: b, type: agent, harness: claude, model: opus, prompt: second task}
  - {id: ok, type: handoff}
`, map[string]*scripted{"claude": claude, "pi": pi})
	f.wait(Failed)
	if err := f.e.Continue("r", "a", "", ContinueOptions{Harness: strptr("pi"), All: true}); err != nil {
		t.Fatal(err)
	}
	f.wait(Waiting)
	if len(pi.requests) != 2 {
		t.Fatalf("run-wide choice was not used by the explicit step: %+v", pi.requests)
	}
	if req := pi.requests[1]; req.Model != "" {
		t.Errorf("explicit Claude model leaked into Pi: %+v", req)
	}
	if got := f.run().Workflow.Step("b").Harness; got != "claude" {
		t.Errorf("source step definition was changed to %q", got)
	}

	f.e.Close()
	f.open()
	f.wait(Waiting)
	if err := f.e.Rerun("r", "b", true, "again after restart"); err != nil {
		t.Fatal(err)
	}
	f.wait(Waiting)
	if len(pi.requests) != 3 {
		t.Fatalf("persisted run-wide choice was lost after restart: %+v", pi.requests)
	}
}

func TestContinueRunScopeLeavesRunningAttemptAndAppliesToParallelWork(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	claude := &scripted{resumes: true, fn: func(ctx context.Context, _ int, req harness.Request) (string, error) {
		switch {
		case strings.Contains(req.Prompt, "fail me"):
			return "", errors.New("failed")
		case strings.Contains(req.Prompt, "already running"):
			once.Do(func() { close(started) })
			<-release
			return "running done", nil
		default:
			return "later claude", nil
		}
	}}
	pi := &scripted{resumes: false, fn: func(_ context.Context, _ int, _ harness.Request) (string, error) { return "pi", nil }}
	f := newContinueFixture(t, `
steps:
  - {id: a, type: agent, needs: [], prompt: fail me}
  - {id: b, type: agent, needs: [], harness: claude, prompt: already running}
  - {id: c, type: agent, needs: [b], harness: claude, model: opus, prompt: later work}
`, map[string]*scripted{"claude": claude, "pi": pi})
	<-started
	for end := time.Now().Add(5 * time.Second); f.run().Steps["a"].Status != Failed; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("independent step did not fail")
		}
	}
	if err := f.e.Continue("r", "a", "", ContinueOptions{Harness: strptr("pi"), All: true}); err != nil {
		t.Fatal(err)
	}
	close(release)
	f.wait(Succeeded)
	for _, req := range claude.requests {
		if strings.Contains(req.Prompt, "already running") && req.Model != "sonnet" {
			t.Errorf("running request changed: %+v", req)
		}
	}
	if len(pi.requests) != 2 {
		t.Fatalf("current and later parallel steps should use Pi, got %+v", pi.requests)
	}
	if strings.Contains(pi.requests[1].Prompt, "later work") && pi.requests[1].Model != "" {
		t.Errorf("future explicit model was not cleared: %+v", pi.requests[1])
	}
}

func TestSessionForkRequiresMatchingHarness(t *testing.T) {
	claude := &scripted{resumes: true, fn: echo}
	pi := &scripted{resumes: true, fn: echo}
	f := newContinueFixture(t, `
steps:
  - {id: root, type: agent, prompt: root}
  - {id: next, type: agent, harness: pi, session: root, prompt: next}
`, map[string]*scripted{"claude": claude, "pi": pi})
	f.wait(Succeeded)
	if req := pi.requests[0]; req.SessionID != "" || req.Fork || !strings.Contains(req.Prompt, "output 1") {
		t.Errorf("cross-harness session fork = %+v", req)
	}
}

// A fork was meant to carry the earlier conversation, so an attempt with no
// session to resume must be told what came out of it.
func TestContinuingASessionStepKeepsTheEarlierWork(t *testing.T) {
	const earlier = "Earlier in this task you reported:\n\nthe plan is blue"
	for _, c := range []struct {
		name    string
		silent  int // how many of the step's attempts end before a session id
		harness string
		resumed bool
	}{
		{"stopped before a session id", 1, "claude", false},
		{"continued with another harness", 0, "other", false},
		{"resumed", 0, "claude", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			planner := &scripted{resumes: true, fn: func(context.Context, int, harness.Request) (string, error) { return "the plan is blue", nil }}
			builder := func(silent int) *scripted {
				return &scripted{resumes: true, silent: silent, fn: func(_ context.Context, n int, req harness.Request) (string, error) {
					if strings.Contains(req.Prompt, "carry on") {
						return "built", nil
					}
					return "", errors.New("stopped early")
				}}
			}
			hs := map[string]*scripted{"planner": planner, "claude": builder(c.silent), "other": builder(0)}
			f := newContinueFixture(t, `
steps:
  - {id: root, type: agent, harness: planner, prompt: root}
  - {id: next, type: agent, harness: claude, session: root, prompt: build it}
`, hs)
			f.wait(Failed)
			if err := f.e.Continue("r", "next", "carry on", ContinueOptions{Harness: &c.harness}); err != nil {
				t.Fatal(err)
			}
			f.wait(Succeeded)
			requests := hs[c.harness].requests
			req := requests[len(requests)-1]
			want := 1
			if c.resumed {
				want = 0
			}
			if (req.SessionID != "") != c.resumed || strings.Count(req.Prompt, earlier) != want || !strings.Contains(req.Prompt, "build it") {
				t.Errorf("session %q, prompt:\n%s", req.SessionID, req.Prompt)
			}
		})
	}
}

func TestLegacySessionOwnershipIsConservative(t *testing.T) {
	w := &workflow.Workflow{Defaults: workflow.AgentSettings{Harness: "claude"}}
	def := &workflow.Step{ID: "a"}
	r := &Run{Workflow: w}
	s := &Step{Attempts: []Attempt{{SessionID: "old"}}}
	if got := r.sessionFor(def, s, "claude", 0); got != "old" {
		t.Errorf("explicit legacy harness should be safe to resume, got %q", got)
	}
	if got := r.sessionFor(def, s, "pi", 0); got != "" {
		t.Errorf("legacy Claude session was used by Pi: %q", got)
	}
	w.Defaults.Harness = ""
	if got := r.sessionFor(def, s, "claude", 0); got != "" {
		t.Errorf("ambiguous legacy session was resumed: %q", got)
	}
}

func TestSessionForTakeOver(t *testing.T) {
	pi := &scripted{resumes: true, fn: echo}
	f := newContinueFixture(t, `steps: [{id: a, type: agent, harness: pi, prompt: go}]`, map[string]*scripted{"pi": pi})
	f.wait(Succeeded)

	if h, id, err := f.e.Session("r", "a", 0); err != nil || h != "pi" || id != "session-1" {
		t.Errorf("Session = %q, %q, %v", h, id, err)
	}
	// Attempts from before the harness was recorded were Claude's.
	f.e.runs["r"].Steps["a"].Attempts[0].Harness = ""
	if h, _, err := f.e.Session("r", "a", 0); err != nil || h != "claude" {
		t.Errorf("legacy Session = %q, %v", h, err)
	}
	f.e.runs["r"].Steps["a"].Attempts[0].SessionID = ""
	if _, _, err := f.e.Session("r", "a", 0); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("no session: err = %v", err)
	}
	for _, c := range []struct {
		run, step string
		attempt   int
	}{{"nope", "a", 0}, {"r", "nope", 0}, {"r", "a", 1}, {"r", "a", -1}} {
		if _, _, err := f.e.Session(c.run, c.step, c.attempt); !errors.Is(err, ErrNotFound) {
			t.Errorf("Session%v: err = %v", c, err)
		}
	}
}
