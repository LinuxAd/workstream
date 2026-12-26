package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

const twoSteps = `
steps:
  - {id: a, type: agent, prompt: One}
  - {id: b, type: agent, needs: [a], prompt: Two, budget_usd: 5}
`

// capped starts a run with a spending cap. Each scripted call costs $1.
func capped(t *testing.T, cap float64, yolo bool, src string, fn func(context.Context, int, harness.Request) (string, error)) *fixture {
	t.Helper()
	f := newFixture(t, fn)
	f.open()
	t.Cleanup(func() { f.e.Close() })
	w, issues := workflow.Parse([]byte("name: T\n" + src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(f.e.StartWithMode("r", "T", "s/t", w, nil, workspace.Workspace{Path: f.ws}, nil, yolo, cap))
	return f
}

func cost(f *fixture, id string) float64 {
	for _, s := range f.e.List() {
		if s.ID == id {
			return s.CostUSD
		}
	}
	f.t.Fatalf("no run %s", id)
	return 0
}

func TestCapStopsTheNextStepAndCanBeRaised(t *testing.T) {
	f := capped(t, 1, false, twoSteps, echo)
	s := f.wait(Failed).Steps["b"]
	want := "This run has reached its spending cap ($1.00 of $1.00). Raise the cap, then continue."
	if s.Error != want || len(f.h.requests) != 1 || len(s.Attempts) != 1 {
		t.Fatalf("step = %+v after %d requests", s, len(f.h.requests))
	}
	if got := f.h.requests[0].BudgetUSD; got != 1 {
		t.Errorf("first budget = %v", got)
	}
	scores, err := f.e.Scores(time.Time{})
	f.must(err)
	if len(scores) != 1 || scores[0].Job != "a" || scores[0].Outcome != outcomeUnchecked {
		t.Errorf("scores = %+v", scores)
	}
	f.must(f.e.SetBudget("r", 3))
	if f.run().Status != Failed {
		t.Fatal("raising the cap restarted the run")
	}
	f.must(f.e.Continue("r", "b", "", ContinueOptions{}))
	f.wait(Succeeded)
	req := f.h.requests[1]
	if req.BudgetUSD != 2 || req.SessionID != "" || !strings.HasSuffix(req.Prompt, "Two") {
		t.Errorf("request = %+v", req)
	}
}

// The smaller of the step's own limit and the rest of the cap applies.
func TestStepBudgetWithinTheCap(t *testing.T) {
	f := capped(t, 10, false, twoSteps, echo)
	f.wait(Succeeded)
	if a, b := f.h.requests[0].BudgetUSD, f.h.requests[1].BudgetUSD; a != 10 || b != 5 {
		t.Errorf("budgets = %v, %v", a, b)
	}
}

func TestContinueAfterCapKeepsTheFeedback(t *testing.T) {
	f := capped(t, 1, false, `
steps:
  - {id: a, type: agent, prompt: One}
  - {id: check, type: shell, needs: [a], run: "test -f fixed", on_fail: {retry: a, max: 1}}
  - {id: judge, type: agent, needs: [check], prompt: Two}
`, echo)
	if s := f.wait(Failed).Steps["a"]; !strings.HasPrefix(s.Error, capReached) {
		t.Fatalf("step = %+v", s)
	}
	f.must(f.e.SetBudget("r", 0))
	f.must(f.e.Continue("r", "a", "", ContinueOptions{}))
	f.wait(Failed) // the check still fails
	if got := f.h.requests[1].Prompt; !strings.Contains(got, `The later step "Check" failed`) {
		t.Errorf("the check's output was lost:\n%s", got)
	}
}

func TestCapStopsAYoloDecision(t *testing.T) {
	f := capped(t, 1, true, `
steps:
  - {id: a, type: agent, prompt: One}
  - {id: review, type: handoff, needs: [a], message: Review}
`, echo)
	s := f.wait(Failed).Steps["review"]
	if !strings.Contains(s.Error, capReached) || len(f.h.requests) != 1 {
		t.Fatalf("step = %+v after %d requests", s, len(f.h.requests))
	}
}

func TestBudgetStopDoesNotClimb(t *testing.T) {
	f := startLadder(t, rungs("weak", "strong"), oneStep, func(context.Context, int, harness.Request) (string, error) {
		return "", harness.BudgetError("Stopped at its spending limit of $1.00")
	})
	s := f.wait(Failed).Steps["work"]
	if len(s.Attempts) != 1 || s.Rung != 0 {
		t.Fatalf("step = %+v", s)
	}
}

func TestBudgetStopOfADecisionDoesNotClimb(t *testing.T) {
	f := startLadder(t, rungs("weak", "strong"), "steps:\n  - {id: review, type: handoff, message: Review}\n", func(context.Context, int, harness.Request) (string, error) {
		return "", harness.BudgetError("Stopped at its spending limit of $1.00")
	})
	f.wait(Waiting)
	f.must(f.e.EnableYolo("r"))
	if s := f.wait(Failed).Steps["review"]; len(s.Attempts) != 1 {
		t.Fatalf("step = %+v", s)
	}
}

func TestSpendRollsUpThroughChildren(t *testing.T) {
	f := capped(t, 3, false, "steps:\n  - {id: a, type: agent, prompt: One}\n", echo)
	f.wait(Succeeded)
	w, issues := workflow.Parse([]byte("name: C\nsteps:\n  - {id: a, type: agent, prompt: Child}\n"))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	done := func(id string) {
		for end := time.Now().Add(8 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			b, err := f.e.Get(id)
			f.must(err)
			if !strings.Contains(string(b), `"status":"running"`) {
				return
			}
			if time.Now().After(end) {
				t.Fatal("still running: " + id)
			}
		}
	}
	for _, c := range [][2]string{{"r", "child"}, {"child", "grandchild"}, {"grandchild", "over"}} {
		f.must(f.e.StartChild(c[0], "a", c[1], "C", "s/c", w, nil, workspace.Workspace{Path: t.TempDir()}))
		done(c[1])
	}
	for id, want := range map[string]float64{"r": 3, "child": 2, "grandchild": 1, "over": 0} {
		if got := cost(f, id); got != want {
			t.Errorf("%s cost = %v, want %v", id, got, want)
		}
	}
	if len(f.h.requests) != 3 || f.h.requests[2].BudgetUSD != 1 {
		t.Errorf("requests = %+v", f.h.requests)
	}
	// A child's id applies to its root.
	f.must(f.e.SetBudget("grandchild", 9))
	if got := f.run().BudgetUSD; got != 9 {
		t.Errorf("root budget = %v", got)
	}
	if err := f.e.SetBudget("r", -1); err == nil {
		t.Error("a negative cap was accepted")
	}
	if !errors.Is(harness.BudgetError("x"), harness.ErrBudget) {
		t.Error("BudgetError does not match ErrBudget")
	}
}
