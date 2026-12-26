package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/LinuxAd/workstream/internal/workflow"
)

// Score is how one finished agent attempt turned out. It carries no prompt,
// output or path.
type Score struct {
	At       time.Time `json:"at"`
	Harness  string    `json:"harness"`
	Model    string    `json:"model,omitempty"`  // as requested
	Models   []string  `json:"models,omitempty"` // those that answered
	Job      string    `json:"job"`              // the step id, or "decision" for Yolo decisions
	Workflow string    `json:"workflow"`
	Repo     string    `json:"repo,omitempty"` // base name only
	Outcome  string    `json:"outcome"`        // held, unchecked, reworked or failed
	Class    string    `json:"class,omitempty"`
	CostUSD  float64   `json:"cost_usd,omitempty"`
	Tokens   int       `json:"tokens,omitempty"`
	Turns    int       `json:"turns,omitempty"`
	Seconds  float64   `json:"seconds"`
	Rung     int       `json:"rung,omitempty"`
	Group    string    `json:"group,omitempty"`
	Winner   bool      `json:"winner,omitempty"`
}

const (
	outcomeHeld      = "held"
	outcomeUnchecked = "unchecked"
	outcomeReworked  = "reworked"
	outcomeFailed    = "failed"
)

// scores judges every finished agent attempt of a run.
func (r *Run) scores() []Score {
	repo := r.Workspace.Repo
	if repo == "" && r.Workspace.Type != "scratch" {
		repo = r.Workspace.Path
	}
	if repo != "" {
		repo = filepath.Base(repo)
	}
	// A comparison has no on_fail, so its check never sends work back.
	check := r.Steps["check"]
	checkFailed := r.WorkflowID == "compare" && check != nil && check.Status == Failed &&
		!strings.Contains(check.Error, errInterrupted.Error()) && !strings.Contains(check.Error, capReached)

	// Work still rejected when a check loop ran out was never sent back again.
	rejected := map[string]bool{}
	for _, def := range r.Workflow.Steps {
		if s := r.Steps[def.ID]; def.OnFail != nil && s.Status == Failed && strings.HasSuffix(s.Error, loopsExhausted) {
			rejected[def.OnFail.Retry] = true
		}
	}

	var out []Score
	for _, def := range r.Workflow.Steps {
		s := r.Steps[def.ID]
		// The reason and position of the attempt at the work that follows each one.
		next, last := "", true
		for i := len(s.Attempts) - 1; i >= 0; i-- {
			a := &s.Attempts[i]
			decision := a.Reason == ReasonYolo
			reworked := !decision && (next == ReasonCheck || last && (rejected[def.ID] || checkFailed && def.Type == workflow.TypeAgent))
			// The win goes to the attempt that produced what was judged, not to
			// earlier rungs of the ladder.
			winner := r.Winner && !decision && last
			judge := decision || def.Verdict || def.CheckFile != ""
			held := judge || winner || next == ReasonFeedback || last && r.checked(def.ID)
			if !decision {
				next, last = a.Reason, false
			}
			if a.Harness == "" || a.FinishedAt == nil || a.Status == Cancelled || strings.Contains(a.Error, errInterrupted.Error()) || strings.Contains(a.Error, capReached) || strings.HasPrefix(a.Error, upperFirst(errPreflight.Error())) {
				continue
			}
			sc := Score{
				At: a.StartedAt, Harness: a.Harness, Model: a.Model, Models: a.Models,
				Job: def.ID, Workflow: r.Workflow.Name, Repo: repo, Outcome: outcomeHeld,
				CostUSD: a.CostUSD, Turns: a.Turns, Seconds: a.FinishedAt.Sub(a.StartedAt).Seconds(),
				Tokens: a.InputTokens + a.OutputTokens + a.CacheReadTokens + a.CacheCreationTokens,
				Rung:   a.Rung,
				Group:  r.Group,
				Winner: winner,
			}
			if decision {
				sc.Job = "decision"
			}
			// A judge that says FAIL, or a decision to fail, is a job done.
			judged := a.Judged || a.Error == "The verdict was FAIL" || decision && strings.HasPrefix(a.Message, "fail: ")
			switch {
			case a.Status == Failed && !judged:
				sc.Outcome, sc.Class = outcomeFailed, failureClass(a)
			case reworked:
				sc.Outcome = outcomeReworked
			case !held:
				sc.Outcome = outcomeUnchecked
			}
			out = append(out, sc)
		}
	}
	return out
}

// checked reports whether something that can reject a step's work has passed
// it: a handoff, a verdict, a check file, a step with on_fail, or the check of a
// comparison. Any other shell step might only be delivering the work.
func (r *Run) checked(id string) bool {
	for _, d := range r.Workflow.Descendants(id) {
		def := r.Workflow.Step(d)
		if r.Steps[d].Status == Succeeded && (def.Type == workflow.TypeHandoff || def.Verdict || def.CheckFile != "" || def.OnFail != nil || r.WorkflowID == "compare" && d == "check") {
			return true
		}
	}
	return false
}

var failureClasses = []struct {
	class string
	match *regexp.Regexp
}{
	{"output_limit", regexp.MustCompile(`(?i)output limit`)},
	{"timeout", regexp.MustCompile(`(?i)time limit for this step|decision stopped after \d+ minutes`)},
	{"budget", regexp.MustCompile(`(?i)budget limit|spending limit`)},
	{"limit", regexp.MustCompile(`(?i)\b429\b|rate.?limit|usage limit|hit your .*limit`)},
	{"invalid_reply", regexp.MustCompile(`(?i)without giving a verdict|without writing check file|malformed check verdict|check file is empty|invalid decision|invalid action|decision needs a non-empty comment`)},
}

func failureClass(a *Attempt) string {
	for _, c := range failureClasses {
		if c.match.MatchString(a.Error) {
			return c.class
		}
	}
	// A decision that replied, but with form values that could not be used.
	if a.Reason == ReasonYolo && a.Message != "" {
		return "invalid_reply"
	}
	return "other"
}

func (e *Engine) scoresPath() string { return filepath.Join(e.opt.Home, "scores.jsonl") }

// keepScores saves a run's records before the run is deleted.
func (e *Engine) keepScores(r *Run) error {
	// The leading newline keeps a line cut short by a crash apart from these.
	b := []byte("\n")
	for _, s := range r.scores() {
		line, err := json.Marshal(s)
		if err != nil {
			return err
		}
		b = append(append(b, line...), '\n')
	}
	if len(b) == 1 {
		return nil
	}
	f, err := os.OpenFile(e.scoresPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}

// Scores returns the records of attempts started since the given time, from
// deleted runs as well as present ones.
func (e *Engine) Scores(since time.Time) ([]Score, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, err := os.ReadFile(e.scoresPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	all := []Score{}
	for _, line := range bytes.Split(b, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var s Score
		if err := json.Unmarshal(line, &s); err != nil {
			log.Printf("skipping unreadable score: %v", err)
			continue
		}
		all = append(all, s)
	}
	for _, r := range e.runs {
		all = append(all, r.scores()...)
	}
	return slices.DeleteFunc(all, func(s Score) bool { return s.At.Before(since) }), nil
}
