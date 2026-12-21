package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
)

// Bound decision loops separately from workflow check retries, even across resets.
const maxYoloDecisions = 3

// EnableYolo enables unattended decisions on a live run and its live descendants.
// Child creation and this traversal use the same lock, so a concurrently created
// child either appears here or inherits the updated parent mode when it starts.
func (e *Engine) EnableYolo(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.runs[id]
	if r == nil {
		return ErrNotFound
	}
	if r.Yolo {
		return nil
	}
	if r.Status != Running && r.Status != Waiting {
		return errors.New("Only a running or waiting run can switch to yolo mode")
	}
	var enable func(*Run)
	enable = func(run *Run) {
		if run.Status != Running && run.Status != Waiting {
			return
		}
		run.Yolo = true
		for _, child := range e.runs {
			if child.ParentRunID == run.ID {
				enable(child)
			}
		}
		e.advance(run)
	}
	enable(r)
	return nil
}

type yoloDecision struct {
	Action  string            `json:"action"`
	Comment string            `json:"comment"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func parseYoloDecision(output string) (yoloDecision, error) {
	var d yoloDecision
	dec := json.NewDecoder(strings.NewReader(output))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return d, fmt.Errorf("invalid decision JSON: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return d, errors.New("decision must be a single JSON object")
	}
	d.Comment = strings.TrimSpace(d.Comment)
	if d.Comment == "" {
		return d, errors.New("decision needs a non-empty comment")
	}
	return d, nil
}

// launchDecision starts a separate, read-only decision session. The original
// step's session is never replaced by the decision agent's session.
// Caller holds e.mu.
func (e *Engine) launchDecision(r *Run, def *workflow.Step, s *Step) {
	if s.YoloDecisions >= maxYoloDecisions {
		finish(s, Failed, "Yolo decision limit reached; review the run before continuing")
		return
	}
	s.YoloDecisions++
	settings := e.agentSettings(r, def, s)
	fields, _ := json.Marshal(def.Fields)
	var task string
	if def.Type == workflow.TypeHandoff {
		task = fmt.Sprintf("Review this handoff: %s\nRevision target: %s\nForm fields (JSON): %s\nChoose action approve, revise (only if a revision target is present), or fail. For approval, put form values in fields as a JSON object of strings. For revision, comment must explain the changes needed.", r.values().Render(def.Message), def.Revise, fields)
	} else {
		task = fmt.Sprintf("Answer this agent question: %s\nOriginal task: %s\nThe agent's output: %s\nChoose action answer, with the answer in comment, or fail.", s.Question, r.values().Render(def.Prompt), tail(s.Output, 12000))
	}
	prompt := fmt.Sprintf("You are independently deciding instead of the human for this workflow. Review the available work carefully; do not approve work that needs changes. Never invent credentials, secrets, or facts that require a person; choose fail if the decision cannot responsibly be made. Return exactly one JSON object, no Markdown: {\"action\":\"approve|revise|answer|fail\",\"comment\":\"reason or answer\",\"fields\":{}}. The comment must be non-empty.\n\nPrevious work:\n%s\n\n%s", r.handover(def), task)
	a := Attempt{Reason: ReasonYolo, Status: Running, StartedAt: time.Now(), Harness: settings.Harness, Model: settings.Model, Prompt: prompt}
	s.Status, s.Error = Running, ""
	s.Attempts = append(s.Attempts, a)
	n := len(s.Attempts) - 1
	h, err := e.opt.Harness(settings.Harness)
	if err != nil {
		finish(s, Failed, "Yolo decision: "+err.Error())
		return
	}
	req := harness.Request{Dir: r.Workspace.Path, System: "You are an independent decision agent in an unattended workflow. Respond only in the requested JSON format.", Prompt: prompt, Model: settings.Model, Effort: settings.Effort, Permissions: "read", BudgetUSD: settings.BudgetUSD}
	key := r.ID + "/" + def.ID
	ctx, cancel := context.WithCancelCause(context.Background())
	e.cancels[key] = cancel
	timeout := time.Duration(settings.TimeoutMinutes) * time.Minute
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer cancel(nil)
		log, err := e.openLog(r.ID, def.ID, n)
		var res harness.Result
		if err == nil {
			err = e.acquire(ctx, log)
			if err == nil {
				tctx, stop := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("Yolo decision stopped after %d minutes", settings.TimeoutMinutes))
				pk := processKey{r.ID, def.ID, n}
				tctx = harness.WithProcess(tctx, func(pid int) {
					e.mu.Lock()
					defer e.mu.Unlock()
					if pid == 0 {
						delete(e.processes, pk)
					} else {
						e.processes[pk] = pid
					}
				})
				res, err = h.Run(tctx, req, func(ev harness.Event) {
					if ev.Kind == harness.KindModel {
						e.addModel(r, s, n, ev.Text)
						return
					}
					log.emit(ev)
				})
				stop()
				e.release()
			}
			log.close()
		}
		e.completeDecision(r, def, n, key, res, err)
	}()
}

func (e *Engine) completeDecision(r *Run, def *workflow.Step, n int, key string, res harness.Result, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := r.Steps[def.ID]
	a := &s.Attempts[n]
	a.Output, a.CostUSD, a.Turns, a.Denials = res.Output, res.CostUSD, res.Turns, res.Denials
	a.Usage = res.Usage
	if a.FinishedAt != nil { // cancelled or reset while the agent was running
		e.save(r)
		return
	}
	delete(e.cancels, key)
	var d yoloDecision
	if err == nil {
		d, err = parseYoloDecision(res.Output)
	}
	if err == nil {
		a.Message = d.Action + ": " + d.Comment
		switch {
		case d.Action == "fail":
			err = errors.New(d.Comment)
		case def.Type == workflow.TypeHandoff && d.Action == "approve":
			var values map[string]string
			values, err = workflow.CheckValues(def.Fields, d.Fields)
			if err == nil {
				finish(s, Succeeded, "")
				s.Output, s.Fields, s.DecidedBy = d.Comment, values, "agent"
			}
		case def.Type == workflow.TypeHandoff && d.Action == "revise" && def.Revise != "":
			finish(s, Succeeded, "")
			r.clearLoops()
			e.sendBack(r, def.Revise, FollowUp{ReasonFeedback, d.Comment})
		case def.Type == workflow.TypeAgent && s.Question != "" && d.Action == "answer":
			finish(s, Succeeded, "")
			s.Status, s.Question, s.Next = Pending, "", &FollowUp{ReasonAnswer, d.Comment}
		default:
			err = fmt.Errorf("invalid action %q for this decision", d.Action)
		}
	}
	if err != nil {
		finish(s, Failed, "Yolo decision: "+err.Error())
	}
	e.advance(r)
}
