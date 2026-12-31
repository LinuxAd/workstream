package engine

import (
	"strings"
	"time"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

type Status string

const (
	Pending   Status = "pending"
	Running   Status = "running"
	Waiting   Status = "waiting"
	Succeeded Status = "succeeded"
	Failed    Status = "failed"
	Skipped   Status = "skipped"
	Cancelled Status = "cancelled"
)

type Run struct {
	ID         string             `json:"id"`
	Title      string             `json:"title"`
	WorkflowID string             `json:"workflow_id"` // source/name
	Workflow   *workflow.Workflow `json:"workflow"`
	Inputs     map[string]string  `json:"inputs"`
	Pinned     bool               `json:"pinned,omitempty"`
	// Context is the workflow's context files as they were when the run started.
	Context []workflow.ContextFile `json:"context,omitempty"`
	// StepContext holds factory context files named only in step-level context
	// lists, kept separate so steps that inherit Context never see them.
	StepContext []workflow.ContextFile `json:"step_context,omitempty"`
	Scaffold    string                 `json:"scaffold,omitempty"`
	Workspace   workspace.Workspace    `json:"workspace"`
	Status      Status                 `json:"status"`
	CreatedAt   time.Time              `json:"created_at"`
	UpdatedAt   time.Time              `json:"updated_at"`
	FinishedAt  *time.Time             `json:"finished_at,omitempty"`
	Steps       map[string]*Step       `json:"steps"`
	ParentRunID string                 `json:"parent_run_id,omitempty"`
	ParentStep  string                 `json:"parent_step,omitempty"`
	Yolo        bool                   `json:"yolo,omitempty"`
	// LaunchAgent applies to this run and its descendants, below Continue choices.
	LaunchAgent *AgentChoice `json:"launch_agent,omitempty"`
	// AgentOverride applies to future agent attempts in this run. It never
	// changes the source workflow or an attempt that has already started.
	AgentOverride *AgentChoice `json:"agent_override,omitempty"`
	// BudgetUSD caps what a root run and its descendants may spend. 0 is no
	// cap. It is never set on a child run.
	BudgetUSD float64 `json:"budget_usd,omitempty"`
	// Group ties together the runs of one comparison. Winner marks the one the
	// person judged best. KeptCommit records the commit created when kept.
	Group      string `json:"group,omitempty"`
	Winner     bool   `json:"winner,omitempty"`
	KeptCommit string `json:"kept_commit,omitempty"`
	// Review looks for lasting improvements in what a person asked to change.
	Review *Review `json:"review,omitempty"`
}

// ChildRun tracks one triggered workflow run from a foreach step.
type ChildRun struct {
	Index  int    `json:"index"`
	Item   string `json:"item"`
	RunID  string `json:"run_id,omitempty"`
	Title  string `json:"title,omitempty"`
	Status Status `json:"status"`
	Error  string `json:"error,omitempty"`
}

// Step is the state of one workflow step within a run.
type Step struct {
	Status Status `json:"status"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
	// Question is set while an agent waits for an answer.
	Question string            `json:"question,omitempty"`
	Fields   map[string]string `json:"fields,omitempty"`
	// Children holds the triggered runs for a foreach step.
	Children []ChildRun `json:"children,omitempty"`
	// Loops counts how often on_fail has sent work back since a person last
	// stepped in or the step last passed.
	Loops int `json:"loops,omitempty"`
	// YoloDecisions bounds automated review and question loops, including resets.
	YoloDecisions int    `json:"yolo_decisions,omitempty"`
	DecidedBy     string `json:"decided_by,omitempty"`
	// Rung is the step's place on the model ladder, counted from 0.
	Rung     int       `json:"rung,omitempty"`
	Attempts []Attempt `json:"attempts"`
	// Next is the follow-up to open the next attempt with, if any.
	Next *FollowUp `json:"next,omitempty"`
	// AgentOverride takes precedence over the run-wide choice for this step.
	AgentOverride *AgentChoice `json:"agent_override,omitempty"`
}

// FollowUp continues earlier work rather than starting a step afresh.
type FollowUp struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Climbed starts a new conversation: the step has moved up the ladder.
	Climbed bool `json:"climbed,omitempty"`
}

// AgentChoice is a persisted harness and model selection. An empty Model asks
// the selected harness (or the Settings default for that harness) to choose.
type AgentChoice struct {
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
}

// LadderModel is the model name that picks the agent from the model ladder.
const LadderModel = "ladder"

const (
	ReasonStart    = "start"
	ReasonEscalate = "escalate" // the agent failed, so the next rung takes over
	ReasonFeedback = "feedback" // a person asked for changes
	ReasonAnswer   = "answer"   // a person answered the agent's question
	ReasonCheck    = "check"    // a later step failed
	ReasonResume   = "resume"   // picking up after an interruption or error
	ReasonYolo     = "yolo"     // an independent agent decided for the user
)

type Attempt struct {
	Reason  string   `json:"reason"`
	Harness string   `json:"harness,omitempty"`
	Model   string   `json:"model,omitempty"`  // as requested
	Models  []string `json:"models,omitempty"` // those that answered, as the harness reports them
	// Rung (from 1) of Rungs, for attempts made on the model ladder.
	Rung       int              `json:"rung,omitempty"`
	Rungs      int              `json:"rungs,omitempty"`
	Message    string           `json:"message,omitempty"`
	Prompt     string           `json:"prompt,omitempty"`
	Context    *ContextManifest `json:"context,omitempty"`
	Status     Status           `json:"status"`
	Output     string           `json:"output,omitempty"`
	Error      string           `json:"error,omitempty"`
	Judged     bool             `json:"judged,omitempty"` // failed only because its verdict was fail
	SessionID  string           `json:"session_id,omitempty"`
	CostUSD    float64          `json:"cost_usd,omitempty"`
	Turns      int              `json:"turns,omitempty"`
	Denials    []string         `json:"denials,omitempty"`
	StartedAt  time.Time        `json:"started_at"`
	FinishedAt *time.Time       `json:"finished_at,omitempty"`
	harness.Usage
	// Session is the session's running total when the attempt ended.
	Session *harness.Spend `json:"session_spend,omitempty"`
}

func (s *Step) current() *Attempt {
	if len(s.Attempts) == 0 {
		return nil
	}
	return &s.Attempts[len(s.Attempts)-1]
}

// session returns the most recent agent session for the step.
func (s *Step) session() string {
	for i := len(s.Attempts) - 1; i >= 0; i-- {
		if id := s.Attempts[i].SessionID; id != "" {
			return id
		}
	}
	return ""
}

// sessionSpend is the last total recorded for a session, which later attempts at
// any step that resume or fork it will report again.
func (r *Run) sessionSpend(id string) harness.Spend {
	var last harness.Spend
	for _, s := range r.Steps {
		for _, a := range s.Attempts {
			if a.SessionID != id {
				continue
			}
			total := harness.Spend{CostUSD: a.CostUSD, Usage: a.Usage} // recorded before totals were
			if a.Session != nil {
				total = *a.Session
			}
			if total.CostUSD > last.CostUSD {
				last = total
			}
		}
	}
	return last
}

// sessionFor returns a session only if it belongs to the selected harness and
// no intervening attempt belongs to another one. Unknown legacy ownership stops
// the search rather than risking a resume of the wrong conversation. A ladder
// attempt (rung above 0) also never reaches back to another rung's session.
func (r *Run) sessionFor(def *workflow.Step, s *Step, harness string, rung int) string {
	legacy := def.Harness
	if legacy == "" {
		legacy = r.Workflow.Defaults.Harness
	}
	for i := len(s.Attempts) - 1; i >= 0; i-- {
		a := &s.Attempts[i]
		if a.Reason == ReasonYolo {
			continue
		}
		owner := a.Harness
		if owner == "" {
			owner = legacy
		}
		if owner == "" || owner != harness || rung > 0 && a.Rung != rung {
			return ""
		}
		if a.SessionID != "" {
			return a.SessionID
		}
	}
	return ""
}

func (s *Step) done() bool { return s.Status == Succeeded || s.Status == Skipped }

// settle works out the run's status from its steps.
func (r *Run) settle(now time.Time) {
	n := map[Status]int{}
	for _, s := range r.Steps {
		n[s.Status]++
	}
	switch {
	case n[Running] > 0:
		r.Status = Running
	case n[Waiting] > 0:
		r.Status = Waiting
	case n[Failed] > 0:
		r.Status = Failed
	case n[Cancelled] > 0:
		r.Status = Cancelled
	default:
		r.Status = Succeeded
	}
	r.UpdatedAt = now
	if r.Status == Running || r.Status == Waiting {
		r.FinishedAt = nil
	} else if r.FinishedAt == nil {
		r.FinishedAt = &now
	}
}

func (r *Run) values() workflow.Values {
	v := workflow.Values{
		Workspace: r.Workspace.Path,
		Inputs:    r.Inputs,
		Outputs:   map[string]string{},
		Fields:    map[string]map[string]string{},
	}
	for id, s := range r.Steps {
		if s.Output != "" {
			v.Outputs[id] = s.Output
		}
		if s.Fields != nil {
			v.Fields[id] = s.Fields
		}
	}
	return v
}

// Ask is what a waiting step asks of a person: an agent's question, or a
// handoff's message with its references filled in.
func (r *Run) Ask(id string) string {
	if q := r.Steps[id].Question; q != "" {
		return q
	}
	return r.values().Render(r.Workflow.Step(id).Message)
}

// Summary is what lists need to know about a run.
type Summary struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Workflow    string        `json:"workflow"`
	WorkflowID  string        `json:"workflow_id"`
	Category    string        `json:"category,omitempty"`
	Project     string        `json:"project"` // the repo or project worked on; empty for scratch runs
	Status      Status        `json:"status"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
	FinishedAt  *time.Time    `json:"finished_at,omitempty"`
	CostUSD     float64       `json:"cost_usd"` // includes child runs, as the engine publishes it
	BudgetUSD   float64       `json:"budget_usd,omitempty"`
	ParentRunID string        `json:"parent_run_id,omitempty"`
	Steps       []StepSummary `json:"steps"`
	Group       string        `json:"group,omitempty"`
	Winner      bool          `json:"winner,omitempty"`
	Pinned      bool          `json:"pinned,omitempty"`
	Suggestions int           `json:"suggestions,omitempty"` // improvements nobody has decided on
}

type StepSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Status Status `json:"status"`
	Asking bool   `json:"asking,omitempty"`
	Error  string `json:"error,omitempty"`
	// Harness and model of the step's most recent agent attempt. Shown in
	// the UI even after the step and run have finished.
	Harness string   `json:"harness,omitempty"`
	Model   string   `json:"model,omitempty"`
	Models  []string `json:"models,omitempty"`
}

// cost is what the run's own attempts and review spent, without its child runs.
func (r *Run) cost() float64 {
	var total float64
	for _, s := range r.Steps {
		for _, a := range s.Attempts {
			total += a.CostUSD
		}
	}
	if r.Review != nil {
		total += r.Review.CostUSD
	}
	return total
}

func (r *Run) summary() Summary {
	s := Summary{
		ID: r.ID, Title: r.Title, Workflow: r.Workflow.Name, WorkflowID: r.WorkflowID, Category: r.Workflow.Category,
		Status: r.Status, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, FinishedAt: r.FinishedAt,
		ParentRunID: r.ParentRunID, BudgetUSD: r.BudgetUSD, CostUSD: r.cost(),
		Group: r.Group, Winner: r.Winner, Pinned: r.Pinned, Suggestions: r.Review.undecided(),
	}
	if r.Workspace.Repo != "" {
		s.Project = r.Workspace.Repo
	} else if r.Workspace.Type != "scratch" {
		s.Project = r.Workspace.Path
	}
	for _, d := range r.Workflow.Steps {
		st := r.Steps[d.ID]
		msg, _, _ := strings.Cut(st.Error, "\n")
		var harness, model string
		var models []string
		if a := st.current(); a != nil {
			harness = a.Harness
			model = a.Model
			models = a.Models
		}
		s.Steps = append(s.Steps, StepSummary{d.ID, d.Name, d.Type, st.Status, st.Question != "", msg, harness, model, models})
	}
	return s
}
