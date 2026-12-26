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
)

func TestStaleCheckFileDoesNotPassAgent(t *testing.T) {
	ws := newTestWS(t)
	mustWriteWS(t, ws.Path, "out/check.md", "pass\n")
	f := startWithWorkspace(t, `
steps:
  - {id: judge, type: agent, prompt: Judge, check_file: out/check.md}
`, ws, func(context.Context, int, harness.Request) (string, error) { return "done", nil })
	got := f.wait(Failed)
	if msg := got.Steps["judge"].Error; !strings.Contains(msg, "without writing check file") {
		t.Errorf("error = %q", msg)
	}
}

func TestStaleCheckFileDoesNotPassShell(t *testing.T) {
	ws := newTestWS(t)
	mustWriteWS(t, ws.Path, "check.md", "pass\n")
	f := startWithWorkspace(t, `
steps:
  - {id: check, type: shell, run: "true", check_file: check.md}
`, ws, nil)
	f.wait(Failed)
}

func TestCheckFileRewrittenUnchangedPasses(t *testing.T) {
	ws := newTestWS(t)
	mustWriteWS(t, ws.Path, "check.md", "pass\n")
	f := startWithWorkspace(t, `
steps:
  - {id: judge, type: agent, prompt: Judge, check_file: check.md}
`, ws, func(_ context.Context, _ int, req harness.Request) (string, error) {
		return "done", os.WriteFile(filepath.Join(req.Dir, "check.md"), []byte("pass\n"), 0o644)
	})
	f.wait(Succeeded)
}

func TestResumedJudgeIsToldToWriteItsCheckFileAgain(t *testing.T) {
	ws := newTestWS(t)
	f := startWithWorkspace(t, `
steps:
  - {id: judge, type: agent, prompt: Judge, check_file: check.md}
`, ws, func(_ context.Context, n int, req harness.Request) (string, error) {
		if err := os.WriteFile(filepath.Join(req.Dir, "check.md"), []byte("pass\n"), 0o644); err != nil {
			return "", err
		}
		if n == 1 {
			return "", errors.New("lost the connection")
		}
		return "done", nil
	})
	f.wait(Failed)
	f.must(f.e.Rerun("r", "judge", true, ""))
	f.wait(Succeeded)
	if p := f.h.requests[1].Prompt; !strings.Contains(p, "check.md again") {
		t.Errorf("prompt = %s", p)
	}
}

func TestUnchangedRequiredFileIsNoted(t *testing.T) {
	ws := newTestWS(t)
	mustWriteWS(t, ws.Path, "plan.md", "old plan\n")
	f := startWithWorkspace(t, `
steps:
  - {id: plan, type: agent, prompt: Plan, produces: [plan.md, new.md]}
`, ws, func(_ context.Context, _ int, req harness.Request) (string, error) {
		return "done", os.WriteFile(filepath.Join(req.Dir, "new.md"), []byte("x"), 0o644)
	})
	f.wait(Succeeded)
	events, err := f.e.Events("r", "plan", 0)
	f.must(err)
	var all string
	for _, e := range events {
		all += string(e) + "\n"
	}
	if !strings.Contains(all, "plan.md was already there") || strings.Contains(all, "new.md was") {
		t.Errorf("events = %s", all)
	}
}

func TestMissingInputsNeitherClimbNorScore(t *testing.T) {
	for name, step := range map[string]string{
		"contract": "{id: work, type: agent, contract: gone.md, model: ladder}",
		"context":  "{id: work, type: agent, prompt: Work, context: [gone.md], model: ladder}",
	} {
		t.Run(name, func(t *testing.T) {
			f := startLadder(t, rungs("weak", "strong"), "steps:\n  - "+step+"\n", echo)
			got := f.wait(Failed)
			s := got.Steps["work"]
			if len(s.Attempts) != 1 || s.Rung != 0 || len(f.h.requests) != 0 {
				t.Fatalf("attempts = %d, rung = %d, calls = %d", len(s.Attempts), s.Rung, len(f.h.requests))
			}
			if sc := scores(f.fixture); len(sc) != 0 {
				t.Errorf("scores = %+v", sc)
			}
			mustWriteWS(t, f.ws, "gone.md", "Do the work\n")
			f.must(f.e.Rerun("r", "work", true, ""))
			got = f.wait(Succeeded)
			if a := got.Steps["work"].Attempts[1]; a.Rung != 1 {
				t.Errorf("continued on rung %d", a.Rung)
			}
		})
	}
}

func TestScoresCheckFileVerdictsAndUncheckedWork(t *testing.T) {
	f := start(t, `
steps:
  - {id: work, type: agent, prompt: Work}
  - {id: judge, type: agent, prompt: Judge, check_file: check.md}
  - {id: after, type: agent, prompt: After}
  - {id: push, type: shell, run: "true"}
`, func(_ context.Context, n int, req harness.Request) (string, error) {
		body := "fail: too short\n"
		if n > 2 {
			body = "pass\n"
		}
		return "done", os.WriteFile(filepath.Join(req.Dir, "check.md"), []byte(body), 0o644)
	})
	f.wait(Failed)
	if got := outcomes(scores(f)); !slices.Equal(got, []string{"judge held", "work unchecked"}) {
		t.Fatalf("after a fail = %v", got)
	}
	f.must(f.e.Rerun("r", "judge", false, ""))
	f.wait(Succeeded)
	if got := outcomes(scores(f)); !slices.Equal(got, []string{"after unchecked", "judge held", "judge held", "work held"}) {
		t.Fatalf("after a pass = %v", got)
	}
}
