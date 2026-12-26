package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

// totals is a harness that reports a session's running total, as Claude Code does.
type totals struct {
	scripted
	earlier []harness.Spend
}

func (h *totals) Run(ctx context.Context, req harness.Request, emit func(harness.Event)) (harness.Result, error) {
	h.earlier = append(h.earlier, req.Earlier)
	res, err := h.scripted.Run(ctx, req, emit)
	total := harness.Spend{CostUSD: req.Earlier.CostUSD + res.CostUSD}
	res.Session = &total
	return res, err
}

func TestResumedAndForkedSessionsAreToldWhatWasSpent(t *testing.T) {
	f := newFixture(t, nil)
	h := &totals{scripted: scripted{resumes: true, fn: func(_ context.Context, n int, _ harness.Request) (string, error) {
		if n < 3 {
			return "", errors.New("lost the connection")
		}
		return "done", nil
	}}}
	f.open()
	t.Cleanup(func() { f.e.Close() })
	f.e.opt.Harness = func(string) (harness.Harness, error) { return h, nil }
	w, issues := workflow.Parse([]byte("name: T\nsteps:\n  - {id: a, type: agent, prompt: A}\n  - {id: b, type: agent, prompt: B, session: a}\n"))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(f.e.Start("r", "T", "s/t", w, nil, workspace.Workspace{Path: f.ws}))
	f.wait(Failed)
	f.must(f.e.Rerun("r", "a", true, ""))
	f.wait(Failed)
	f.must(f.e.Rerun("r", "a", true, ""))
	f.wait(Succeeded)
	for i, want := range []float64{0, 1, 2, 3} {
		if h.earlier[i].CostUSD != want {
			t.Errorf("attempt %d was told $%v, want $%v", i+1, h.earlier[i].CostUSD, want)
		}
	}
	if run := f.run(); run.cost() != 4 {
		t.Errorf("run cost = %v", run.cost())
	}
}
