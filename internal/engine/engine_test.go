package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/telemetry"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

// scripted is a harness whose behaviour each test supplies.
type scripted struct {
	mu       sync.Mutex
	requests []harness.Request
	resumes  bool
	model    string // reported as the one that answered
	silent   int    // how many calls, from the first, end before a session is reported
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
	if n <= s.silent {
		id = ""
	} else {
		emit(harness.Event{Kind: harness.KindSession, Text: id})
	}
	if s.model != "" {
		emit(harness.Event{Kind: harness.KindModel, Text: s.model})
	}
	emit(harness.Event{Kind: harness.KindText, Text: "working"})
	out, err := s.fn(ctx, n, req)
	return harness.Result{Output: out, SessionID: id, CostUSD: 1, Usage: testUsage}, err
}

var testUsage = harness.Usage{InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheCreationTokens: 4}

type fixture struct {
	t       *testing.T
	e       *Engine
	h       *scripted
	dir     string
	ws      string
	metrics *telemetry.Store
	reopen  func() // set by startWithChildren: a new engine on the same directory
}

func newFixture(t *testing.T, fn func(context.Context, int, harness.Request) (string, error)) *fixture {
	f := &fixture{t: t, h: &scripted{resumes: true, fn: fn}, dir: t.TempDir(), ws: t.TempDir()}
	f.metrics = telemetry.Open(f.dir, true)
	t.Cleanup(f.metrics.Close)
	return f
}

func (f *fixture) wantTelemetry(starts, counts map[string]uint64) {
	f.t.Helper()
	got := f.metrics.Snapshot()
	if !maps.Equal(got.Starts, starts) || !maps.Equal(got.Counts, counts) {
		f.t.Fatalf("telemetry = %+v, want starts %v and counts %v", got, starts, counts)
	}
}

func (f *fixture) open() {
	e, err := New(Options{
		Dir:         f.dir,
		Home:        f.dir,
		Telemetry:   f.metrics,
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
	f := newFixture(t, fn)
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

func TestRunSummaryCategory(t *testing.T) {
	r := Run{Workflow: &workflow.Workflow{Name: "Demo", Category: "programming"}}
	if got := r.summary().Category; got != "programming" {
		t.Errorf("summary category = %q", got)
	}

	var restored Run
	if err := json.Unmarshal([]byte(`{"workflow":{"name":"Old demo","steps":[]}}`), &restored); err != nil {
		t.Fatal(err)
	}
	if got := restored.summary().Category; got != "" {
		t.Errorf("legacy summary category = %q", got)
	}
	encoded, err := json.Marshal(restored.summary())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"category"`) {
		t.Errorf("empty category was serialised: %s", encoded)
	}
}

func TestAttemptRecordsTokens(t *testing.T) {
	f := start(t, `
steps:
  - {id: work, type: agent, prompt: Work}
  - {id: check, type: shell, needs: [work], run: "true"}
`, echo)
	f.wait(Succeeded)
	b, err := f.e.Get("r")
	f.must(err)
	var r struct {
		Steps map[string]struct{ Attempts []map[string]any }
	}
	f.must(json.Unmarshal(b, &r))
	for key, want := range map[string]float64{"input_tokens": 1, "output_tokens": 2, "cache_read_tokens": 3, "cache_creation_tokens": 4} {
		if got := r.Steps["work"].Attempts[0][key]; got != want {
			t.Errorf("agent %s = %v, want %v", key, got, want)
		}
		if got, ok := r.Steps["check"].Attempts[0][key]; ok {
			t.Errorf("shell step has %s = %v", key, got)
		}
	}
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
	f.wantTelemetry(map[string]uint64{"root/other/1/1/0/0/linear": 1}, map[string]uint64{
		"check/retry": 1, "outcome/root/succeeded": 1,
	})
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
	starts := map[string]uint64{"root/other/1/1/0/0/linear": 1}
	f.wantTelemetry(starts, map[string]uint64{"check/retry": 2, "outcome/root/failed": 1})
	f.must(f.e.Accept("r", "test"))
	f.wait(Succeeded)
	f.wantTelemetry(starts, map[string]uint64{"check/retry": 2, "outcome/root/failed": 1, "outcome/root/succeeded": 1})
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
	starts := map[string]uint64{"root/other/1/1/0/0/linear": 1}
	f.wantTelemetry(starts, map[string]uint64{"outcome/root/cancelled": 1, "outcome/root/succeeded": 1})
	f.must(f.e.Rerun("r", "b", false, ""))
	f.wait(Succeeded)
	f.wantTelemetry(starts, map[string]uint64{"outcome/root/cancelled": 1, "outcome/root/succeeded": 2})
}

func TestRestart(t *testing.T) {
	f := start(t, two, block)
	for f.run().Steps["a"].session() == "" {
		time.Sleep(time.Millisecond)
	}
	w, issues := workflow.Parse([]byte("name: Finished\nsteps: [{id: ok, type: handoff}]"))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(f.e.Start("finished", "Finished", "s/finished", w, nil, workspace.Workspace{Path: f.ws}))
	f.must(f.e.Approve("finished", "ok", "", nil))
	before := f.metrics.Snapshot()
	// Restore the on-disk snapshot from before orderly shutdown to model a crash.
	path := filepath.Join(f.dir, "r", "run.json")
	running, err := os.ReadFile(path)
	f.must(err)
	f.e.Close()
	f.must(os.WriteFile(path, running, 0o600))
	f.open()
	r := f.wait(Failed)
	if !strings.Contains(r.Steps["a"].Error, "Interrupted") {
		t.Errorf("error = %q", r.Steps["a"].Error)
	}
	// Neither the completed run nor the startup failure is a new event.
	f.wantTelemetry(before.Starts, before.Counts)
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

func TestDeleteFailedWorktreeRun(t *testing.T) {
	for name, tc := range map[string]struct{ run string }{
		"with uncommitted edits": {"echo half-done > a.txt; echo new > b.txt; exit 1"},
		"with a clean worktree":  {"exit 1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, echo)
			f.open()
			t.Cleanup(f.e.Close)
			repo := t.TempDir()
			f.must(os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644))
			for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "commit", "-qm", "x"}} {
				_, err := workspace.Git(repo, args...)
				f.must(err)
			}
			const branch = "workstream/t-r"
			ws, err := workspace.Worktree(repo, filepath.Join(f.dir, "worktrees", "r"), branch)
			f.must(err)
			w, issues := workflow.Parse([]byte("name: T\nsteps:\n  - {id: edit, type: shell, run: '" + tc.run + "'}\n"))
			if len(issues) > 0 {
				t.Fatal(issues)
			}
			f.must(f.e.Start("r", "T", "s/t", w, nil, ws))
			f.wait(Failed)

			if err := f.e.Delete("r"); err != nil {
				t.Errorf("a failed run could not be deleted: %v", err)
			}
			if _, err := f.e.Get("r"); !errors.Is(err, ErrNotFound) {
				t.Errorf("the run is still listed: %v", err)
			}
			if _, err := os.Stat(ws.Path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the worktree is still there: %v", err)
			}
			// The run committed nothing, so its branch holds no work to keep.
			left, err := workspace.Git(repo, "branch", "--list", branch)
			f.must(err)
			if left != "" {
				t.Errorf("the branch was left behind: %s", left)
			}
		})
	}
}

// startWithChildren calls each gate just before the nth child run is created.
func startWithChildren(t *testing.T, src string, childYAML string, fn func(ctx context.Context, n int, req harness.Request) (string, error), gates ...func(n int)) (*fixture, *[]string) {
	t.Helper()
	var started []string
	var smu sync.Mutex
	f := newFixture(t, fn)
	childW, issues := workflow.Parse([]byte(childYAML))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.reopen = func() {
		e, err := New(Options{
			Dir:         f.dir,
			Home:        f.dir,
			Harness:     func(string) (harness.Harness, error) { return f.h, nil },
			MaxParallel: func() int { return 4 },
			Telemetry:   f.metrics,
			OnUpdate:    func(Update) {},
			Notify:      func(Summary, string) {},
			StartChild: func(parent Run, stepID, ref, title string, inputs map[string]string) (string, error) {
				smu.Lock()
				n := len(started) + 1
				id := fmt.Sprintf("child-%s-%d", stepID, n)
				started = append(started, title+"|"+inputs["task"])
				smu.Unlock()
				for _, gate := range gates {
					gate(n)
				}
				w := *childW
				if err := f.e.StartChild(parent.ID, stepID, id, title, "s/"+ref, &w, inputs, workspace.Workspace{Path: t.TempDir()}); err != nil {
					return "", err
				}
				return id, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.e = e
	}
	f.reopen()
	t.Cleanup(func() { f.e.Close() })
	w, issues := workflow.Parse([]byte("name: T\ninputs: [{id: items, default: ''}]\n" + src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	if err := f.e.Start("r", "T", "s/t", w, map[string]string{"items": "- alpha\n- beta\n- gamma"}, workspace.Workspace{Path: f.ws}); err != nil {
		t.Fatal(err)
	}
	return f, &started
}

func TestForeachSequential(t *testing.T) {
	src := `
steps:
  - id: list
    type: agent
    prompt: list items
  - id: each
    type: foreach
    items: "{{steps.list.output}}"
    workflow: child
    title: "Item {{index}}: {{item}}"
    with:
      task: "{{item}}"
  - id: done
    type: agent
    prompt: "Summary: {{steps.each.output}}"
`
	child := `
name: Child
inputs: [{id: task}]
steps:
  - id: work
    type: agent
    prompt: "Do {{inputs.task}}"
`
	f, started := startWithChildren(t, src, child, func(_ context.Context, _ int, req harness.Request) (string, error) {
		if strings.Contains(req.Prompt, "list items") {
			return "- alpha\n- beta", nil
		}
		return "finished " + req.Prompt, nil
	})
	r := f.wait(Succeeded)
	if len(*started) != 2 {
		t.Fatalf("started = %v, want 2", *started)
	}
	if (*started)[0] != "Item 1: alpha|alpha" || (*started)[1] != "Item 2: beta|beta" {
		t.Errorf("started = %v", *started)
	}
	if len(r.Steps["each"].Children) != 2 {
		t.Fatalf("children = %+v", r.Steps["each"].Children)
	}
	for _, c := range r.Steps["each"].Children {
		if c.Status != Succeeded {
			t.Errorf("child %+v not succeeded", c)
		}
	}
	if !strings.Contains(r.Steps["each"].Output, "alpha") || !strings.Contains(r.Steps["each"].Output, "beta") {
		t.Errorf("output = %q", r.Steps["each"].Output)
	}
	f.wantTelemetry(map[string]uint64{"root/other/2-3/0/0/1/linear": 1, "child/other/1/0/0/0/linear": 2},
		map[string]uint64{"outcome/root/succeeded": 1, "outcome/child/succeeded": 2})
}

func TestForeachParallelAndEmpty(t *testing.T) {
	src := `
steps:
  - id: empty
    type: foreach
    items: "[]"
    workflow: child
  - id: each
    type: foreach
    items: '["one","two"]'
    workflow: child
    parallel: true
    with:
      task: "{{item}}"
`
	child := `
name: Child
inputs: [{id: task}]
steps:
  - id: work
    type: agent
    prompt: "Do {{inputs.task}}"
`
	f, started := startWithChildren(t, src, child, func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return "ok", nil
	})
	r := f.wait(Succeeded)
	if r.Steps["empty"].Status != Succeeded || r.Steps["empty"].Output != "No items to run." {
		t.Errorf("empty = %+v", r.Steps["empty"])
	}
	if len(*started) != 2 {
		t.Errorf("started = %v, want 2", *started)
	}
	if len(r.Steps["each"].Children) != 2 {
		t.Errorf("children = %+v", r.Steps["each"].Children)
	}
}

func TestForeachChildFailureFailsParent(t *testing.T) {
	src := `
steps:
  - id: each
    type: foreach
    items: '["ok","boom"]'
    workflow: child
    with:
      task: "{{item}}"
`
	child := `
name: Child
inputs: [{id: task}]
steps:
  - id: work
    type: agent
    prompt: "{{inputs.task}}"
`
	f, _ := startWithChildren(t, src, child, func(_ context.Context, _ int, req harness.Request) (string, error) {
		if strings.Contains(req.Prompt, "boom") {
			return "", errors.New("exploded")
		}
		return "ok", nil
	})
	r := f.wait(Failed)
	if !strings.Contains(r.Steps["each"].Error, "1 of 2 triggered runs failed") {
		t.Errorf("error = %q", r.Steps["each"].Error)
	}
	if r.Steps["each"].Children[0].Status != Succeeded || r.Steps["each"].Children[1].Status != Failed {
		t.Errorf("children = %+v", r.Steps["each"].Children)
	}
	f.wantTelemetry(map[string]uint64{"root/other/0/0/0/1/linear": 1, "child/other/1/0/0/0/linear": 2},
		map[string]uint64{"outcome/root/failed": 1, "outcome/child/succeeded": 1, "outcome/child/failed": 1})
}

func TestForeachWaitsForChildHandoff(t *testing.T) {
	src := `
steps:
  - id: each
    type: foreach
    items: '["one"]'
    workflow: child
    with:
      task: "{{item}}"
`
	child := `
name: Child
inputs: [{id: task}]
steps:
  - id: ok
    type: handoff
`
	f, _ := startWithChildren(t, src, child, echo)
	var childID string
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		r := f.run()
		if cs := r.Steps["each"].Children; len(cs) == 1 && cs[0].Status == Waiting {
			childID = cs[0].RunID
			break
		}
	}
	if childID == "" {
		t.Fatal("child run never entered waiting state")
	}
	f.must(f.e.Approve(childID, "ok", "", nil))
	r := f.wait(Succeeded)
	if r.Steps["each"].Children[0].Status != Succeeded {
		t.Errorf("children = %+v", r.Steps["each"].Children)
	}
}

func TestForeachCancelCancelsChild(t *testing.T) {
	src := `
steps:
  - id: each
    type: foreach
    items: '["one"]'
    workflow: child
    with:
      task: "{{item}}"
`
	child := `
name: Child
inputs: [{id: task}]
steps:
  - id: work
    type: agent
    prompt: "slow"
`
	f, _ := startWithChildren(t, src, child, block)
	var childID string
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		r := f.run()
		if cs := r.Steps["each"].Children; len(cs) == 1 && cs[0].RunID != "" {
			childID = cs[0].RunID
			break
		}
	}
	if childID == "" {
		t.Fatal("child run did not start")
	}
	f.must(f.e.Cancel("r"))
	f.wait(Cancelled)
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		b, err := f.e.Get(childID)
		if err != nil {
			t.Fatal(err)
		}
		var cr Run
		json.Unmarshal(b, &cr)
		if cr.Status == Cancelled {
			return
		}
	}
	t.Fatal("child run was not cancelled when parent was cancelled")
}

// The page decides how to show an attempt by whether it has a session, so it
// must hear about the session while the step is still running.
func TestSessionIsPublishedAtOnce(t *testing.T) {
	release := make(chan struct{})
	f := newFixture(t, func(context.Context, int, harness.Request) (string, error) { <-release; return "ok", nil })
	updates := make(chan Update, 100)
	e, err := New(Options{Dir: f.dir, Telemetry: f.metrics, Harness: func(string) (harness.Harness, error) { return f.h, nil },
		MaxParallel: func() int { return 1 }, OnUpdate: func(u Update) { updates <- u }, Notify: func(Summary, string) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	defer close(release)
	w, issues := workflow.Parse([]byte("name: T\nsteps: [{id: a, type: agent, prompt: go}]"))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	if err := e.Start("r", "T", "src/t", w, nil, workspace.Workspace{Type: "scratch", Path: f.ws}); err != nil {
		t.Fatal(err)
	}
	// The run is announced before the harness starts, so look at what had been
	// published by the time the first event arrives, which follows the session.
	runs := 0
	for end := time.After(5 * time.Second); ; {
		select {
		case u := <-updates:
			if u.Run != nil {
				runs++
			}
			if u.Event != nil {
				if runs < 2 {
					t.Errorf("%d run updates before the first event; the session was not announced", runs)
				}
				return
			}
		case <-end:
			t.Fatal("no event arrived")
		}
	}
}

func TestReportedModelsArePublishedAtOnce(t *testing.T) {
	release := make(chan struct{})
	f := newFixture(t, func(context.Context, int, harness.Request) (string, error) { <-release; return "ok", nil })
	f.h.model = "vendor/served"
	f.open()
	t.Cleanup(func() { f.e.Close() })
	w, issues := workflow.Parse([]byte("name: T\nsteps: [{id: a, type: agent, prompt: go}]"))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(f.e.Start("r", "T", "s/t", w, nil, workspace.Workspace{Path: f.ws}))
	var during []string
	for end := time.Now().Add(5 * time.Second); len(during) == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if as := f.run().Steps["a"].Attempts; len(as) > 0 {
			during = as[0].Models
		}
	}
	close(release)
	r := f.wait(Succeeded)
	if !slices.Equal(during, []string{"vendor/served"}) || !slices.Equal(r.Steps["a"].Attempts[0].Models, during) {
		t.Errorf("models while running = %v, afterwards = %v", during, r.Steps["a"].Attempts[0].Models)
	}
	if sum := r.summary().Steps[0]; sum.Harness != "claude" || !slices.Equal(sum.Models, during) {
		t.Errorf("step summary after completion = %+v", sum)
	}
	b, err := os.ReadFile(eventPath(f.e.runDir("r"), "a", 0))
	if err != nil || strings.Contains(string(b), "vendor/served") {
		t.Errorf("the model belongs on the attempt, not in its activity: %s, %v", b, err)
	}
}

func TestIntegrationsReachTheHarness(t *testing.T) {
	f := start(t, `
steps:
  - {id: a, type: agent, prompt: x, integrations: true}
  - {id: b, type: agent, prompt: y}
`, echo)
	f.wait(Succeeded)
	if !f.h.requests[0].Integrations || f.h.requests[1].Integrations {
		t.Errorf("integrations = %v, %v", f.h.requests[0].Integrations, f.h.requests[1].Integrations)
	}
}

func TestFreeAgentsAreCappedButPaidOnesRun(t *testing.T) {
	release := make(chan struct{})
	started := make(chan string, 10)
	f := newFixture(t, func(_ context.Context, _ int, req harness.Request) (string, error) {
		started <- req.Model
		<-release
		return "ok", nil
	})
	e, err := New(Options{Dir: f.dir, Telemetry: f.metrics, Harness: func(string) (harness.Harness, error) { return f.h, nil },
		MaxParallel: func() int { return 3 }, MaxParallelFree: func() int { return 1 },
		IsFree:   func(_, model string) bool { return model == "free" },
		OnUpdate: func(Update) {}, Notify: func(Summary, string) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	open := sync.OnceFunc(func() { close(release) })
	t.Cleanup(open) // runs before Close, which waits for the agents
	w, issues := workflow.Parse([]byte(`name: T
steps:
  - {id: a, type: agent, prompt: go, model: free, needs: []}
  - {id: b, type: agent, prompt: go, model: free, needs: []}
  - {id: c, type: agent, prompt: go, model: paid, needs: []}
`))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(e.Start("r", "T", "s/t", w, nil, workspace.Workspace{Type: "scratch", Path: f.ws}))
	next := func() string {
		select {
		case m := <-started:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("no agent started")
			return ""
		}
	}
	first := []string{next(), next()}
	slices.Sort(first)
	if !slices.Equal(first, []string{"free", "paid"}) {
		t.Errorf("started = %q", first)
	}
	select {
	case m := <-started:
		t.Errorf("a second %s agent started", m)
	case <-time.After(100 * time.Millisecond):
	}
	open()
	if m := next(); m != "free" {
		t.Errorf("then %q started", m)
	}
}

func TestSetPinned(t *testing.T) {
	f := newFixture(t, nil)
	var mu sync.Mutex
	var updates []Update
	e, err := New(Options{
		Dir:         f.dir,
		Home:        f.dir,
		Telemetry:   f.metrics,
		Harness:     func(string) (harness.Harness, error) { return f.h, nil },
		MaxParallel: func() int { return 2 },
		OnUpdate: func(u Update) {
			mu.Lock()
			updates = append(updates, u)
			mu.Unlock()
		},
		Notify: func(Summary, string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.e = e
	defer func() { f.e.Close() }()

	w, issues := workflow.Parse([]byte(`name: T
steps:
  - {id: a, type: shell, run: echo ok}
`))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(f.e.Start("r", "T", "s/t", w, nil, workspace.Workspace{Type: "scratch", Path: f.ws}))
	f.wait(Succeeded)

	if err := f.e.SetPinned("missing", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing run err = %v, want ErrNotFound", err)
	}

	mu.Lock()
	updates = nil
	mu.Unlock()

	f.must(f.e.SetPinned("r", true))
	f.must(f.e.SetPinned("r", true)) // idempotent: no second update
	if got := f.e.List(); len(got) != 1 || !got[0].Pinned {
		t.Fatalf("List() = %+v, want Pinned=true", got)
	}
	mu.Lock()
	if len(updates) != 1 || updates[0].Run == nil || !updates[0].Run.Pinned {
		t.Fatalf("updates after pin = %+v, want one Pinned=true update", updates)
	}
	mu.Unlock()

	// Survives reload.
	f.e.Close()
	f.open()
	if got := f.e.List(); len(got) != 1 || !got[0].Pinned {
		t.Fatalf("List() after reload = %+v, want Pinned=true", got)
	}

	f.must(f.e.SetPinned("r", false))
	f.e.Close()
	f.open()
	if got := f.e.List(); len(got) != 1 || got[0].Pinned {
		t.Fatalf("List() after unpin reload = %+v, want Pinned=false", got)
	}
}
