package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LinuxAd/multi-tasker/internal/harness"
	"github.com/LinuxAd/multi-tasker/internal/workflow"
	"github.com/LinuxAd/multi-tasker/internal/workspace"
)

// scripted is a harness whose behaviour each test supplies.
type scripted struct {
	mu       sync.Mutex
	requests []harness.Request
	resumes  bool
	fn       func(ctx context.Context, n int, req harness.Request) (string, error)
}

func (s *scripted) Resumes() bool { return s.resumes }

func (s *scripted) Run(ctx context.Context, req harness.Request, emit func(harness.Event)) (harness.Result, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	n := len(s.requests)
	s.mu.Unlock()
	id := fmt.Sprintf("session-%d", n)
	if req.SessionID != "" && !req.Fork {
		id = req.SessionID
	}
	emit(harness.Event{Kind: harness.KindSession, Text: id})
	emit(harness.Event{Kind: harness.KindText, Text: "working"})
	out, err := s.fn(ctx, n, req)
	return harness.Result{Output: out, SessionID: id, CostUSD: 1}, err
}

type fixture struct {
	t   *testing.T
	e   *Engine
	h   *scripted
	dir string
	ws  string
}

func (f *fixture) open() {
	e, err := New(Options{
		Dir:         f.dir,
		Harness:     func(string) (harness.Harness, error) { return f.h, nil },
		MaxParallel: func() int { return 2 },
		OnUpdate:    func(Update) {},
		Notify:      func(Summary, string) {},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.e = e
}

func start(t *testing.T, src string, fn func(ctx context.Context, n int, req harness.Request) (string, error)) *fixture {
	t.Helper()
	f := &fixture{t: t, h: &scripted{resumes: true, fn: fn}, dir: t.TempDir(), ws: t.TempDir()}
	f.open()
	t.Cleanup(func() { f.e.Close() })
	w, issues := workflow.Parse([]byte("name: T\ninputs: [{id: idea, default: x}]\n" + src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	if err := f.e.Start("r", "T", "s/t", w, map[string]string{"idea": "a 'quoted' $idea"}, workspace.Workspace{Path: f.ws}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) run() Run {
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

func (f *fixture) wait(want Status) Run {
	f.t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if r := f.run(); r.Status == want {
			return r
		}
	}
	b, _ := json.MarshalIndent(f.run().Steps, "", " ")
	f.t.Fatalf("run never became %s: %s", want, b)
	return Run{}
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func echo(_ context.Context, n int, _ harness.Request) (string, error) {
	return fmt.Sprintf("output %d", n), nil
}

func TestHandoverAndShellEnvironment(t *testing.T) {
	f := start(t, `
steps:
  - {id: a, type: agent, prompt: "Do {{inputs.idea}}"}
  - {id: ok, type: handoff, fields: [{id: colour, label: Colour}]}
  - {id: b, type: agent, prompt: next}
  - {id: sh, type: shell, run: 'printf "%s|%s" "$INPUT_IDEA" "$STEP_OK_FIELD_COLOUR"'}
`, echo)
	f.wait(Waiting)
	f.must(f.e.Approve("r", "ok", "looks good", map[string]string{"colour": "red"}))
	r := f.wait(Succeeded)
	if p := f.h.requests[0].Prompt; p != "Do a 'quoted' $idea" {
		t.Errorf("first prompt = %q", p)
	}
	for _, want := range []string{"output 1", "looks good", "Colour: red", "decided by a person"} {
		if !strings.Contains(f.h.requests[1].Prompt, want) {
			t.Errorf("second prompt lacks %q: %s", want, f.h.requests[1].Prompt)
		}
	}
	if got := r.Steps["sh"].Output; got != "a 'quoted' $idea|red" {
		t.Errorf("shell output = %q", got)
	}
	if ev, err := f.e.Events("r", "a", 0); err != nil || len(ev) != 1 {
		t.Errorf("events = %s, %v", ev, err)
	}
}

func TestReviseResumesTheSessionAndReturns(t *testing.T) {
	f := start(t, `
steps:
  - {id: a, type: agent, prompt: go}
  - {id: mid, type: shell, run: echo mid}
  - {id: ok, type: handoff, revise: a}
`, echo)
	f.wait(Waiting)
	if err := f.e.Revise("r", "ok", " "); err == nil {
		t.Error("empty feedback accepted")
	}
	f.must(f.e.Revise("r", "ok", "make it blue"))
	r := f.wait(Waiting)
	for len(r.Steps["mid"].Attempts) < 2 {
		r = f.wait(Waiting)
	}
	req := f.h.requests[1]
	if req.SessionID != "session-1" || req.Fork || !strings.Contains(req.Prompt, "make it blue") {
		t.Errorf("request = %+v", req)
	}
	if r.Steps["a"].Output != "output 2" {
		t.Errorf("output = %q", r.Steps["a"].Output)
	}
	f.must(f.e.Approve("r", "ok", "", nil))
	f.wait(Succeeded)
}

func TestHarnessWithoutSessionsGetsFullContext(t *testing.T) {
	f := start(t, `
steps:
  - {id: a, type: agent, prompt: original task}
  - {id: ok, type: handoff, revise: a}
`, echo)
	f.h.resumes = false
	f.wait(Waiting)
	f.must(f.e.Revise("r", "ok", "make it blue"))
	for len(f.run().Steps["a"].Attempts) < 2 {
		time.Sleep(time.Millisecond)
	}
	f.wait(Waiting)
	for _, want := range []string{"original task", "output 1", "make it blue"} {
		if !strings.Contains(f.h.requests[1].Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
}

func TestQuestion(t *testing.T) {
	f := start(t, "steps: [{id: a, type: agent, prompt: go, produces: [x]}]", func(_ context.Context, n int, req harness.Request) (string, error) {
		if n == 1 {
			return "I looked.\n\n**NEEDS HUMAN:** Which region?\nEU or US?", nil
		}
		os.WriteFile(filepath.Join(req.Dir, "x"), nil, 0o644)
		return "done", nil
	})
	if q := f.wait(Waiting).Steps["a"].Question; q != "Which region?\nEU or US?" {
		t.Errorf("question = %q", q)
	}
	f.must(f.e.Answer("r", "a", "EU"))
	f.wait(Succeeded)
	if req := f.h.requests[1]; req.SessionID != "session-1" || !strings.Contains(req.Prompt, "EU") {
		t.Errorf("request = %+v", req)
	}
}

const loop = `
steps:
  - {id: build, type: agent, prompt: build}
  - {id: test, type: shell, run: 'echo "broken thing"; test -f fixed', on_fail: {retry: build, max: 2}}
`

func TestCheckLoopFixes(t *testing.T) {
	f := start(t, loop, func(_ context.Context, n int, req harness.Request) (string, error) {
		if n == 2 {
			os.WriteFile(filepath.Join(req.Dir, "fixed"), nil, 0o644)
		}
		return "ok", nil
	})
	r := f.wait(Succeeded)
	if len(f.h.requests) != 2 || !strings.Contains(f.h.requests[1].Prompt, "broken thing") {
		t.Errorf("requests = %+v", f.h.requests)
	}
	if r.Steps["test"].Loops != 0 {
		t.Error("loops not cleared after passing")
	}
}

func TestCheckLoopStopsAtLimitAndCanBeAccepted(t *testing.T) {
	f := start(t, loop, echo)
	r := f.wait(Failed)
	if len(f.h.requests) != 3 {
		t.Errorf("agent ran %d times, want 3", len(f.h.requests))
	}
	if !strings.Contains(r.Steps["test"].Error, "exited with code 1") {
		t.Errorf("error = %q", r.Steps["test"].Error)
	}
	f.must(f.e.Accept("r", "test"))
	f.wait(Succeeded)
}

func TestVerdictLoop(t *testing.T) {
	f := start(t, `
steps:
  - {id: build, type: agent, prompt: build}
  - {id: judge, type: agent, prompt: judge, verdict: true, on_fail: {retry: build}}
`, func(_ context.Context, n int, _ harness.Request) (string, error) {
		return map[int]string{1: "built", 2: "Missing tests.\n**VERDICT: FAIL**", 3: "fixed", 4: "VERDICT: PASS"}[n], nil
	})
	f.wait(Succeeded)
	if !strings.Contains(f.h.requests[2].Prompt, "Missing tests") {
		t.Errorf("fix prompt = %q", f.h.requests[2].Prompt)
	}
}

func TestMissingVerdictAndProducts(t *testing.T) {
	for src, want := range map[string]string{
		"steps: [{id: a, type: agent, prompt: go, verdict: true}]":    "without giving a verdict",
		"steps: [{id: a, type: agent, prompt: go, produces: [a.md]}]": "without creating a.md",
	} {
		r := start(t, src, echo).wait(Failed)
		if !strings.Contains(r.Steps["a"].Error, want) {
			t.Errorf("error = %q, want %q", r.Steps["a"].Error, want)
		}
	}
}

func TestParallelSkipAndSessionFork(t *testing.T) {
	var mu sync.Mutex
	active, most := 0, 0
	f := start(t, `
steps:
  - {id: root, type: agent, prompt: root}
  - {id: a, type: agent, prompt: a, needs: [root], session: root}
  - {id: b, type: agent, prompt: b, needs: [root]}
  - {id: c, type: agent, prompt: c, needs: [root]}
  - {id: no, type: agent, prompt: never, needs: [a, b, c], when: inputs.idea == other}
  - {id: end, type: agent, prompt: end}
`, func(_ context.Context, n int, req harness.Request) (string, error) {
		mu.Lock()
		active++
		most = max(most, active)
		mu.Unlock()
		time.Sleep(60 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return "did " + req.Prompt[len(req.Prompt)-1:], nil
	})
	r := f.wait(Succeeded)
	if most != 2 {
		t.Errorf("most at once = %d, want the limit of 2", most)
	}
	if r.Steps["no"].Status != Skipped || len(f.h.requests) != 5 {
		t.Errorf("no = %s after %d requests", r.Steps["no"].Status, len(f.h.requests))
	}
	forks := 0
	for _, q := range f.h.requests {
		if q.Fork {
			forks++
			if q.SessionID != "session-1" {
				t.Errorf("forked %s", q.SessionID)
			}
		}
	}
	if forks != 1 {
		t.Errorf("forks = %d", forks)
	}
	last := f.h.requests[4].Prompt
	for _, want := range []string{"did a", "did b", "did c"} {
		if !strings.Contains(last, want) {
			t.Errorf("handover through a skipped step lacks %q", want)
		}
	}
}

func block(ctx context.Context, n int, _ harness.Request) (string, error) {
	if n > 1 {
		return "finished", nil
	}
	<-ctx.Done()
	return "", context.Cause(ctx)
}

const two = `
steps:
  - {id: a, type: agent, prompt: go}
  - {id: b, type: shell, run: echo hi}
`

func TestCancelThenContinue(t *testing.T) {
	f := start(t, two, block)
	for len(f.run().Steps["a"].Attempts) == 0 || f.run().Steps["a"].session() == "" {
		time.Sleep(time.Millisecond)
	}
	f.must(f.e.Cancel("r"))
	f.wait(Cancelled)
	f.must(f.e.Rerun("r", "a", true, ""))
	f.wait(Succeeded)
	if req := f.h.requests[1]; req.SessionID != "session-1" || !strings.Contains(req.Prompt, "interrupted") {
		t.Errorf("request = %+v", req)
	}
}

func TestRestart(t *testing.T) {
	f := start(t, two, block)
	for f.run().Steps["a"].session() == "" {
		time.Sleep(time.Millisecond)
	}
	f.e.Close()
	f.open()
	r := f.wait(Failed)
	if !strings.Contains(r.Steps["a"].Error, "Interrupted") {
		t.Errorf("error = %q", r.Steps["a"].Error)
	}
	f.must(f.e.Rerun("r", "a", true, ""))
	f.wait(Succeeded)
	if f.h.requests[1].SessionID != "session-1" {
		t.Error("did not resume the interrupted session")
	}
}

func TestWaitingHandoffSurvivesRestart(t *testing.T) {
	f := start(t, "steps: [{id: h, type: handoff}]", echo)
	f.wait(Waiting)
	f.e.Close()
	f.open()
	f.must(f.e.Approve("r", "h", "", nil))
	f.wait(Succeeded)
}

func TestFailureThenFreshRerunAndDelete(t *testing.T) {
	f := start(t, two, func(_ context.Context, n int, _ harness.Request) (string, error) {
		if n == 1 {
			return "", errors.New("model unavailable")
		}
		return "ok", nil
	})
	r := f.wait(Failed)
	if r.Steps["a"].Error != "Model unavailable" || r.Steps["b"].Status != Pending {
		t.Errorf("steps = %+v %+v", r.Steps["a"], r.Steps["b"])
	}
	if err := f.e.Rerun("r", "b", false, ""); err == nil {
		t.Error("reran a step whose needs had failed")
	}
	f.must(f.e.Rerun("r", "a", false, ""))
	f.wait(Succeeded)
	f.must(f.e.Delete("r"))
	if _, err := f.e.Get("r"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}
