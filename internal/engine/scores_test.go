package engine

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workspace"
)

func scores(f *fixture) []Score {
	f.t.Helper()
	s, err := f.e.Scores(time.Time{})
	f.must(err)
	return s
}

func outcomes(s []Score) []string {
	var out []string
	for _, sc := range s {
		out = append(out, strings.TrimSuffix(sc.Job+" "+sc.Outcome+" "+sc.Class, " "))
	}
	slices.Sort(out)
	return out
}

func TestScoresJudgeAttemptsAndSurviveDelete(t *testing.T) {
	f := start(t, `
steps:
  - {id: work, type: agent, prompt: Secret prompt}
  - {id: judge, type: agent, prompt: Judge, verdict: true, on_fail: {retry: work}}
`, func(_ context.Context, n int, _ harness.Request) (string, error) {
		switch n {
		case 2:
			return "VERDICT: FAIL", nil
		case 4:
			return "VERDICT: PASS", nil
		}
		return "Secret output", nil
	})
	f.wait(Succeeded)
	want := []string{"judge held", "judge held", "work held", "work reworked"}
	got := scores(f)
	if !slices.Equal(outcomes(got), want) {
		t.Fatalf("outcomes = %v", outcomes(got))
	}
	b, err := json.Marshal(got)
	f.must(err)
	for _, private := range []string{"Secret", f.ws} {
		if strings.Contains(string(b), private) {
			t.Errorf("records contain %q: %s", private, b)
		}
	}
	if s := got[0]; s.Harness != "claude" || s.Workflow != "T" || s.Tokens != 10 || s.CostUSD != 1 {
		t.Errorf("record = %+v", s)
	}

	f.must(f.e.Delete("r"))
	if got := outcomes(scores(f)); !slices.Equal(got, want) {
		t.Fatalf("after delete = %v", got)
	}
	info, err := os.Stat(f.e.scoresPath())
	f.must(err)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
	// A line cut short by a crash is skipped.
	file, err := os.OpenFile(f.e.scoresPath(), os.O_APPEND|os.O_WRONLY, 0o600)
	f.must(err)
	_, err = file.WriteString(`{"at":`)
	f.must(err)
	f.must(file.Close())
	if got := scores(f); len(got) != 4 {
		t.Fatalf("with a partial line = %d records", len(got))
	}
	if got, err := f.e.Scores(time.Now().Add(time.Hour)); err != nil || len(got) != 0 {
		t.Fatalf("since = %v, %v", got, err)
	}
}

func TestScoresOfACompareRun(t *testing.T) {
	now := time.Now()
	f := start(t, `
steps:
  - {id: attempt, type: agent, prompt: Work}
  - {id: check, type: shell, run: exit 1}
`, echo)
	f.wait(Failed)
	f.e.mu.Lock()
	f.e.runs["r"].WorkflowID = "compare"
	f.e.runs["r"].Workspace = workspace.Workspace{Type: "new", Path: "/tmp/w", Repo: "/home/x/project"}
	f.e.runs["r"].Group = "g"
	f.e.mu.Unlock()
	if err := f.e.SetWinner("g", "r"); err != nil {
		t.Fatal(err)
	}
	got := scores(f)
	if len(got) != 1 || got[0].Outcome != outcomeReworked || got[0].Repo != "project" || got[0].At.Before(now) || got[0].Group != "g" || !got[0].Winner {
		t.Fatalf("scores = %+v", got)
	}
}

func TestScoresClassesAndExclusions(t *testing.T) {
	now := time.Now()
	attempt := func(reason string, status Status, errText string) Attempt {
		return Attempt{Reason: reason, Harness: "pi", Status: status, Error: errText, StartedAt: now, FinishedAt: &now}
	}
	for errText, want := range map[string]string{
		"The model reached its output limit":                                  "output_limit",
		"You've hit your 5-hour limit · resets 2:20pm · out of usage credits": "limit",
		`429: {"message":"Provider returned error"}`:                          "limit",
		"Claude Code reached a rate limit":                                    "limit",
		"Stopped after 20 minutes, the time limit for this step":              "timeout",
		"The step reached its budget limit":                                   "budget",
		"The agent finished without giving a verdict":                         "invalid_reply",
		`Yolo decision: invalid action "approve" for this decision`:           "invalid_reply",
		"The command exited with code 1":                                      "other",
	} {
		a := attempt(ReasonStart, Failed, errText)
		if got := failureClass(&a); got != want {
			t.Errorf("failureClass(%q) = %s, want %s", errText, got, want)
		}
	}

	f := start(t, "steps:\n  - {id: work, type: agent, prompt: Work}\n", echo)
	f.wait(Succeeded)
	legacy := attempt(ReasonStart, Succeeded, "")
	legacy.Harness = ""
	running := attempt(ReasonStart, Running, "")
	running.FinishedAt = nil
	declined := attempt(ReasonYolo, Failed, "Yolo decision: No")
	declined.Message = "fail: No"
	f.e.mu.Lock()
	f.e.runs["r"].Steps["work"].Attempts = []Attempt{
		legacy, running, declined,
		attempt(ReasonStart, Cancelled, "Cancelled"),
		attempt(ReasonResume, Failed, errInterrupted.Error()),
	}
	f.e.mu.Unlock()
	if got := outcomes(scores(f)); !slices.Equal(got, []string{"decision held"}) {
		t.Fatalf("outcomes = %v", got)
	}
}

func TestScoresWorkRejectedWhenLoopsRunOut(t *testing.T) {
	f := start(t, `
steps:
  - {id: work, type: agent, prompt: Work}
  - {id: check, type: shell, run: "false", on_fail: {retry: work, max: 1}}
`, echo)
	f.wait(Failed)
	if got := outcomes(scores(f)); !slices.Equal(got, []string{"work reworked", "work reworked"}) {
		t.Fatalf("outcomes = %v", got)
	}
}
