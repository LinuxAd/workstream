package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

type ladderFixture struct {
	*fixture
	ladder []AgentChoice
	mu     sync.Mutex
	notes  []string
}

func (f *ladderFixture) open() {
	f.t.Helper()
	e, err := New(Options{
		Dir:       f.dir,
		Telemetry: f.metrics,
		Harness: func(name string) (harness.Harness, error) {
			if name == "missing" {
				return nil, errors.New("Pi is not installed")
			}
			return f.h, nil
		},
		Ladder:      func() []AgentChoice { return f.ladder },
		MaxParallel: func() int { return 2 },
		OnUpdate:    func(Update) {},
		Notify: func(_ Summary, message string) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.notes = append(f.notes, message)
		},
	})
	f.must(err)
	f.e = e
}

func rungs(models ...string) []AgentChoice {
	var out []AgentChoice
	for _, m := range models {
		out = append(out, AgentChoice{Harness: "claude", Model: m})
	}
	return out
}

func startLadder(t *testing.T, ladder []AgentChoice, src string, fn func(context.Context, int, harness.Request) (string, error)) *ladderFixture {
	t.Helper()
	f := &ladderFixture{fixture: newFixture(t, fn), ladder: ladder}
	f.open()
	t.Cleanup(func() { f.e.Close() })
	w, issues := workflow.Parse([]byte("name: T\ndefaults: {model: ladder}\n" + src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(f.e.Start("r", "T", "s/t", w, nil, workspace.Workspace{Path: f.ws}))
	return f
}

const oneStep = "steps:\n  - {id: work, type: agent, prompt: Do the thing}\n"

// weakFails errors on the model "weak" and succeeds on any other.
func weakFails(_ context.Context, _ int, req harness.Request) (string, error) {
	if req.Model == "weak" {
		return "", errors.New("429 rate limited")
	}
	return "done by " + req.Model, nil
}

func TestLadderClimbsOnError(t *testing.T) {
	f := startLadder(t, rungs("weak", "strong"), oneStep, weakFails)
	s := f.wait(Succeeded).Steps["work"]
	if len(s.Attempts) != 2 || s.Rung != 1 || s.Output != "done by strong" {
		t.Fatalf("step = %+v", s)
	}
	first, second := s.Attempts[0], s.Attempts[1]
	if first.Status != Failed || first.Rung != 1 || first.Rungs != 2 || first.Model != "weak" || second.Rung != 2 || second.Reason != ReasonEscalate {
		t.Fatalf("attempts = %+v", s.Attempts)
	}
	req := f.h.requests[1]
	if req.SessionID != "" || req.FailFast || !f.h.requests[0].FailFast {
		t.Errorf("requests = %+v", f.h.requests)
	}
	for _, want := range []string{"Do the thing", "claude, weak", "429 rate limited"} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, req.Prompt)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.notes {
		if strings.Contains(n, "failed") {
			t.Errorf("notified %q", n)
		}
	}
}

func TestLadderStopsAtTop(t *testing.T) {
	f := startLadder(t, rungs("weak", "strong"), oneStep, func(context.Context, int, harness.Request) (string, error) {
		return "", errors.New("broke")
	})
	s := f.wait(Failed).Steps["work"]
	if len(s.Attempts) != 2 || s.Rung != 1 {
		t.Fatalf("step = %+v", s)
	}
}

func TestLadderClimbsOverAMissingHarness(t *testing.T) {
	ladder := []AgentChoice{{Harness: "missing", Model: "weak"}, {Harness: "claude", Model: "strong"}}
	f := startLadder(t, ladder, oneStep, weakFails)
	s := f.wait(Succeeded).Steps["work"]
	if len(s.Attempts) != 2 || s.Attempts[0].Error != "Pi is not installed" {
		t.Fatalf("step = %+v", s)
	}
}

func TestLadderClimbsOnCheckFailureAndKeepsTheFollowUp(t *testing.T) {
	var dir string
	f := startLadder(t, rungs("weak", "mid", "strong"), `steps:
  - {id: work, type: agent, prompt: Do the thing}
  - {id: check, type: shell, needs: [work], run: "test -f ok || { echo no ok file; exit 1; }", on_fail: {retry: work, max: 2}}
`, func(_ context.Context, _ int, req harness.Request) (string, error) {
		dir = req.Dir
		switch req.Model {
		case "mid":
			return "", errors.New("mid broke")
		case "strong":
			return "fixed", os.WriteFile(filepath.Join(dir, "ok"), nil, 0o600)
		}
		return "tried", nil
	})
	r := f.wait(Succeeded)
	work := r.Steps["work"]
	if len(work.Attempts) != 3 || work.Rung != 2 || work.Attempts[1].Reason != ReasonCheck || r.Steps["check"].Rung != 0 {
		t.Fatalf("work = %+v", work)
	}
	for _, i := range []int{1, 2} {
		if req := f.h.requests[i]; req.SessionID != "" || !strings.Contains(req.Prompt, "no ok file") {
			t.Errorf("request %d = %+v", i, req)
		}
	}
}

func TestLadderJudgeDoesNotClimbOnFail(t *testing.T) {
	judged := 0
	f := startLadder(t, rungs("weak", "strong"), `steps:
  - {id: work, type: agent, prompt: Do the thing}
  - {id: judge, type: agent, needs: [work], prompt: Judge it, verdict: true, on_fail: {retry: work, max: 1}}
`, func(_ context.Context, _ int, req harness.Request) (string, error) {
		if !strings.Contains(req.Prompt, "Judge it") {
			return "done", nil
		}
		if judged++; judged == 1 {
			return "VERDICT: FAIL", nil
		}
		return "VERDICT: PASS", nil
	})
	r := f.wait(Succeeded)
	if r.Steps["work"].Rung != 1 || r.Steps["judge"].Rung != 0 {
		t.Fatalf("steps = %+v %+v", r.Steps["work"], r.Steps["judge"])
	}
}

func TestLadderResumesOnTheNewRung(t *testing.T) {
	f := startLadder(t, rungs("weak", "strong"), oneStep, func(_ context.Context, n int, _ harness.Request) (string, error) {
		switch n {
		case 1:
			return "", errors.New("broke")
		case 2:
			return "NEEDS HUMAN: Which?", nil
		}
		return "done", nil
	})
	f.wait(Waiting)
	f.must(f.e.Answer("r", "work", "blue"))
	s := f.wait(Succeeded).Steps["work"]
	if s.Rung != 1 || f.h.requests[2].SessionID != "session-2" || f.h.requests[2].Model != "strong" {
		t.Fatalf("step = %+v, request = %+v", s, f.h.requests[2])
	}
}

func TestLadderDoesNotClimbOnCancelOrClose(t *testing.T) {
	for name, stop := range map[string]func(*ladderFixture){
		"cancel": func(f *ladderFixture) { f.must(f.e.Cancel("r")) },
		"close":  func(f *ladderFixture) {},
	} {
		t.Run(name, func(t *testing.T) {
			started := make(chan struct{}, 4)
			f := startLadder(t, rungs("weak", "strong"), oneStep, func(ctx context.Context, _ int, _ harness.Request) (string, error) {
				started <- struct{}{}
				<-ctx.Done()
				return "", errors.New("killed")
			})
			<-started
			stop(f)
			f.e.Close()
			f.open()
			s := f.run().Steps["work"]
			if len(s.Attempts) != 1 || s.Rung != 0 || s.Next != nil || len(f.h.requests) != 1 {
				t.Fatalf("step = %+v", s)
			}
		})
	}
}

func TestLadderRungSurvivesRestartUntilAFreshRerun(t *testing.T) {
	fail := true
	f := startLadder(t, rungs("weak", "strong"), oneStep, func(context.Context, int, harness.Request) (string, error) {
		if fail {
			return "", errors.New("broke")
		}
		return "done", nil
	})
	f.wait(Failed)
	f.e.Close()
	f.open()
	if s := f.run().Steps["work"]; s.Rung != 1 {
		t.Fatalf("rung = %d", s.Rung)
	}
	fail = false
	f.must(f.e.Continue("r", "work", "", ContinueOptions{}))
	if s := f.wait(Succeeded).Steps["work"]; s.Rung != 1 || f.h.requests[2].Model != "strong" || f.h.requests[2].SessionID != "session-2" {
		t.Fatalf("step = %+v", s)
	}
	f.must(f.e.Rerun("r", "work", false, ""))
	if s := f.wait(Succeeded).Steps["work"]; s.Rung != 0 || f.h.requests[3].Model != "weak" {
		t.Fatalf("step = %+v", s)
	}
}

func TestLadderContinueWithAnotherModelLeavesIt(t *testing.T) {
	f := startLadder(t, rungs("weak"), oneStep, weakFails)
	f.wait(Failed)
	f.must(f.e.Continue("r", "work", "", ContinueOptions{Harness: strptr("claude"), Model: strptr("opus")}))
	a := f.wait(Succeeded).Steps["work"].current()
	if a.Model != "opus" || a.Rungs != 0 {
		t.Fatalf("attempt = %+v", a)
	}
}

func TestEmptyLadderSaysWhereToFillIt(t *testing.T) {
	f := startLadder(t, nil, oneStep, echo)
	s := f.wait(Failed).Steps["work"]
	if !strings.Contains(s.Error, "Settings") || len(s.Attempts) != 1 || len(f.h.requests) != 0 {
		t.Fatalf("step = %+v", s)
	}
}

func TestLadderYoloDecisionClimbs(t *testing.T) {
	for name, bad := range map[string]func() (string, error){
		"error":    func() (string, error) { return "", errors.New("broke") },
		"unusable": func() (string, error) { return "not JSON", nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := startLadder(t, rungs("weak", "strong"), "steps:\n  - {id: review, type: handoff, message: Review}\n",
				func(_ context.Context, _ int, req harness.Request) (string, error) {
					if req.Model == "weak" {
						return bad()
					}
					return `{"action":"approve","comment":"Fine"}`, nil
				})
			f.wait(Waiting)
			f.must(f.e.EnableYolo("r"))
			s := f.wait(Succeeded).Steps["review"]
			if len(s.Attempts) != 2 || s.Rung != 1 || s.YoloDecisions != 1 || s.Attempts[1].Rung != 2 {
				t.Fatalf("step = %+v", s)
			}
		})
	}
}

func TestLadderYoloDecisionErrorAtTopFails(t *testing.T) {
	f := startLadder(t, rungs("a", "b", "c", "d", "e"), "steps:\n  - {id: review, type: handoff, message: Review}\n",
		func(context.Context, int, harness.Request) (string, error) { return "", errors.New("broke") })
	f.wait(Waiting)
	f.must(f.e.EnableYolo("r"))
	// More rungs than maxYoloDecisions: the moves up do not count.
	s := f.wait(Failed).Steps["review"]
	if len(s.Attempts) != 5 || s.YoloDecisions != 1 || s.Error != "Yolo decision: broke" {
		t.Fatalf("step = %+v", s)
	}
}
