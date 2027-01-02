// Package engine runs workflows: it schedules steps, loops on failed checks,
// and stops for people at handoffs.
package engine

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/telemetry"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

var (
	ErrNotFound    = errors.New("not found")
	errInterrupted = errors.New("Interrupted because Workstream stopped. Continue to pick up where it left off.")
	errCancelled   = errors.New("Cancelled")
	errCheck       = errors.New("check failed")
	errPreflight   = errors.New("pre-flight check failed")
)

// Update is sent to listeners when something changes. Exactly one of Run and
// Event is set, or Deleted.
type Update struct {
	RunID   string         `json:"run_id"`
	Run     *Summary       `json:"run,omitempty"`
	Deleted bool           `json:"deleted,omitempty"`
	Step    string         `json:"step,omitempty"`
	Attempt int            `json:"attempt"`
	Event   *harness.Event `json:"event,omitempty"`
}

type Options struct {
	Dir     string // holds one directory per run
	Home    string // keeps scores.jsonl, the history of deleted runs
	Harness func(name string) (harness.Harness, error)
	// ResolveAgent fills in the Settings defaults and reports the effective
	// names for attempt history. It must not start or validate the harness.
	ResolveAgent func(harness, model string) (string, string)
	// DecisionAgent is the Settings choice for Yolo decisions. Nil, or both
	// empty, means the step's own agent selection.
	DecisionAgent func() (harness, model string)
	// Ladder is the Settings list behind the model "ladder", cheapest first.
	Ladder      func() []AgentChoice
	MaxParallel func() int
	OnUpdate    func(Update)
	Telemetry   *telemetry.Store
	// IsFree reports whether an agent runs a free model. Nil means never.
	// MaxParallelFree limits those, within MaxParallel, and is needed with it.
	IsFree          func(harness, model string) bool
	MaxParallelFree func() int
	// Workflow reads a workflow from the library as it is now, or says why it
	// cannot be changed there. Nil means that runs are never reviewed.
	Workflow func(id string) (path, yaml string, err error)
	// Notify is called when a run starts to need a person, or ends.
	Notify func(run Summary, message string)
	// StartChild creates and starts a child workflow run for a foreach step.
	StartChild func(parent Run, stepID, workflowRef, title string, inputs map[string]string) (runID string, err error)
	// WatchRun optionally opens a read-only view of a new non-orchestration run.
	// It runs in the background, after the initial snapshot has been saved.
	WatchRun func(run Summary, runDir, workspace string)
}

type Engine struct {
	opt Options

	mu        sync.Mutex
	runs      map[string]*Run
	cancels   map[string]context.CancelCauseFunc // "run/step" -> cancel the current attempt
	processes map[processKey]int                 // active attempt -> root PID, never persisted
	agents    int                                // agent attempts holding a slot
	free      int                                // of those, ones using a free model
	slots     *sync.Cond
	childCh   chan struct{} // closed and replaced whenever a run changes state
	closed    bool
	loading   bool
	wg        sync.WaitGroup
}

func New(opt Options) (*Engine, error) {
	e := &Engine{opt: opt, runs: map[string]*Run{}, cancels: map[string]context.CancelCauseFunc{}, processes: map[processKey]int{}, childCh: make(chan struct{}), loading: true}
	e.slots = sync.NewCond(&e.mu)
	paths, err := filepath.Glob(filepath.Join(opt.Dir, "*", "run.json"))
	if err != nil {
		return nil, err
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var r Run
		if err := json.Unmarshal(b, &r); err != nil {
			log.Printf("skipping unreadable run %s: %v", p, err)
			continue
		}
		e.runs[r.ID] = &r
		for _, s := range r.Steps {
			if s.Status == Running {
				finish(s, Failed, errInterrupted.Error())
			}
		}
		if r.Review != nil && r.Review.Status == Running {
			r.Review.Status, r.Review.Error = Failed, reviewInterrupted
		}
		if r.Review != nil && r.Review.Suggestions == nil {
			r.Review.Suggestions = []Suggestion{} // older versions saved null when nothing was found
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.runs {
		if r.Status == Running || (r.Yolo && r.Status == Waiting) {
			e.advance(r) // a step may have finished just before the stop
		}
	}
	e.loading = false
	return e, nil
}

// Close interrupts running steps and waits for them to stop.
func (e *Engine) Close() {
	e.mu.Lock()
	e.closed = true
	for _, cancel := range e.cancels {
		cancel(errInterrupted)
	}
	e.slots.Broadcast()
	e.mu.Unlock()
	e.wg.Wait()
}

func (e *Engine) runDir(id string) string { return filepath.Join(e.opt.Dir, id) }

func (e *Engine) save(r *Run) {
	b, err := json.MarshalIndent(r, "", " ")
	if err == nil {
		path := filepath.Join(e.runDir(r.ID), "run.json")
		if err = os.WriteFile(path+".tmp", b, 0o600); err == nil {
			err = os.Rename(path+".tmp", path)
		}
	}
	if err != nil {
		log.Printf("could not save run %s: %v", r.ID, err)
	}
}

// NewID returns a sortable, readable run id.
func NewID() string {
	b := make([]byte, 3)
	rand.Read(b)
	return time.Now().Format("20060102-150405-") + hex.EncodeToString(b)
}

// Start begins a run. The workflow must have passed validation and the
// inputs must have passed workflow.CheckValues.
func (e *Engine) Start(id, title, workflowID string, w *workflow.Workflow, inputs map[string]string, ws workspace.Workspace, launch ...*AgentChoice) error {
	var choice *AgentChoice
	if len(launch) > 0 {
		choice = launch[0]
	}
	return e.start("", "", id, title, workflowID, w, inputs, ws, choice, false, 0, "")
}

// StartWithMode starts a run with the optional unattended decision mode and
// spending cap.
func (e *Engine) StartWithMode(id, title, workflowID string, w *workflow.Workflow, inputs map[string]string, ws workspace.Workspace, choice *AgentChoice, yolo bool, budget float64) error {
	return e.start("", "", id, title, workflowID, w, inputs, ws, choice, yolo, budget, "")
}

// StartInGroup starts one of the runs of a comparison, which differ only in
// their launch agent.
func (e *Engine) StartInGroup(group, id, title, workflowID string, w *workflow.Workflow, inputs map[string]string, ws workspace.Workspace, choice *AgentChoice, budget float64) error {
	return e.start("", "", id, title, workflowID, w, inputs, ws, choice, false, budget, group)
}

// SetWinner marks runID as the best of its comparison, in place of any other.
// An empty runID clears the choice.
func (e *Engine) SetWinner(group, runID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var runs []*Run
	var winner *Run
	for _, r := range e.runs {
		if group != "" && r.Group == group {
			runs = append(runs, r)
			if r.ID == runID {
				winner = r
			}
		}
	}
	switch {
	case len(runs) == 0:
		return ErrNotFound
	case runID == "":
	case winner == nil:
		return errors.New("That run is not part of this comparison")
	case winner.Status == Running || winner.Status == Waiting:
		return errors.New("Wait for the run to finish before choosing it")
	}
	for _, r := range runs {
		if r.Winner == (r == winner) {
			continue
		}
		r.Winner = r == winner
		e.save(r)
		sum := e.summary(r)
		e.opt.OnUpdate(Update{RunID: r.ID, Run: &sum})
	}
	return nil
}

// SetKeptCommit records the commit created when a comparison run is kept.
func (e *Engine) SetKeptCommit(group, runID, commit string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.runs {
		if group != "" && r.Group == group && r.ID == runID {
			r.KeptCommit = commit
			e.save(r)
			sum := e.summary(r)
			e.opt.OnUpdate(Update{RunID: r.ID, Run: &sum})
			return nil
		}
	}
	return ErrNotFound
}

// SetPinned pins or unpins a run so it stays visible in the runs list.
func (e *Engine) SetPinned(runID string, pinned bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[runID]
	if !ok {
		return ErrNotFound
	}
	if r.Pinned == pinned {
		return nil
	}
	r.Pinned = pinned
	e.save(r)
	sum := e.summary(r)
	e.opt.OnUpdate(Update{RunID: r.ID, Run: &sum})
	return nil
}

// StartChild begins a run triggered by a foreach step in a parent run.
func (e *Engine) StartChild(parentID, parentStep, id, title, workflowID string, w *workflow.Workflow, inputs map[string]string, ws workspace.Workspace, launch ...*AgentChoice) error {
	var choice *AgentChoice
	if len(launch) > 0 {
		choice = launch[0]
	}
	return e.start(parentID, parentStep, id, title, workflowID, w, inputs, ws, choice, false, 0, "")
}

func (e *Engine) start(parentID, parentStep, id, title, workflowID string, w *workflow.Workflow, inputs map[string]string, ws workspace.Workspace, launch *AgentChoice, yolo bool, budget float64, group string) error {
	if launch != nil {
		choice := *launch
		launch = &choice
	}
	context, err := workflow.LoadContext(w.Context)
	if err != nil {
		return err
	}
	seenFactory := map[string]bool{}
	for _, p := range w.Context {
		seenFactory[p] = true
	}
	var stepFactoryPaths []string
	for _, s := range w.Steps {
		if s.Type != workflow.TypeAgent {
			continue
		}
		for _, p := range s.Context {
			if workflow.IsFactoryPath(p) && !seenFactory[p] {
				seenFactory[p] = true
				stepFactoryPaths = append(stepFactoryPaths, p)
			}
		}
	}
	stepContext, err := workflow.LoadContext(stepFactoryPaths)
	if err != nil {
		return err
	}
	if w.Scaffold != "" {
		scaffoldSrc := expandHome(w.Scaffold)
		if _, err := ws.CopyScaffold(scaffoldSrc, ws.Type != workflow.WorkspaceRepo); err != nil {
			return err
		}
		if ws.Base, err = workspace.Snapshot(ws.Path); err != nil {
			return err
		}
	}
	now := time.Now()
	r := &Run{
		Context: context, StepContext: stepContext, Scaffold: w.Scaffold,
		ID:      id, Title: title, WorkflowID: workflowID, Workflow: withSetup(w, ws), Inputs: inputs, Workspace: ws,
		CreatedAt: now, Steps: map[string]*Step{},
		ParentRunID: parentID, ParentStep: parentStep, LaunchAgent: launch, BudgetUSD: budget, Group: group,
	}
	for _, s := range r.Workflow.Steps {
		r.Steps[s.ID] = &Step{Status: Pending, Attempts: []Attempt{}}
	}
	if err := os.MkdirAll(filepath.Join(e.runDir(id), "events"), 0o700); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		// None of its steps would start, and a run with nothing left to do
		// counts as succeeded.
		return errInterrupted
	}
	if parentID != "" {
		if parent := e.runs[parentID]; parent != nil {
			yolo = parent.Yolo
		}
	}
	r.Yolo = yolo
	e.runs[id] = r
	e.opt.Telemetry.Start(parentID != "", ws.Type, w)
	e.advance(r)
	if e.opt.WatchRun != nil && !orchestrates(w) {
		sum, dir := e.summary(r), e.runDir(id)
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.opt.WatchRun(sum, dir, ws.Path)
		}()
	}
	return nil
}

func orchestrates(w *workflow.Workflow) bool {
	for _, step := range w.Steps {
		if step.Type == workflow.TypeForeach {
			return true
		}
	}
	return false
}

// advance starts every step that is ready, then saves and announces the run.
// The caller holds the lock.
func (e *Engine) advance(r *Run) {
	was := r.Status
	asked := map[string]bool{}
	for changed := !e.closed; changed; {
		changed = false
		for i := range r.Workflow.Steps {
			def := &r.Workflow.Steps[i]
			s := r.Steps[def.ID]
			if r.Yolo && s.Status == Waiting && (def.Type == workflow.TypeHandoff || s.Question != "") {
				changed = true
				e.launchDecision(r, def, s, "", false)
				continue
			}
			if s.Status != Pending || !e.ready(r, def) {
				continue
			}
			changed = true
			switch {
			case !r.values().Test(def.When):
				s.Status = Skipped
			case def.Type == workflow.TypeHandoff:
				s.Status = Waiting
				if r.Yolo {
					e.launchDecision(r, def, s, "", false)
				} else {
					asked[def.ID] = true
				}
			default:
				e.launch(r, def, s)
			}
		}
	}
	e.changed(r, was)
	for id := range asked {
		e.notify(r, "Your turn: "+r.Workflow.Step(id).Name)
	}
}

func (e *Engine) ready(r *Run, def *workflow.Step) bool {
	for _, n := range def.Needs {
		if !r.Steps[n].done() {
			return false
		}
	}
	return true
}

func (e *Engine) changed(r *Run, was Status) {
	r.settle(time.Now())
	e.save(r)
	close(e.childCh)
	e.childCh = make(chan struct{})
	sum := e.summary(r)
	e.opt.OnUpdate(Update{RunID: r.ID, Run: &sum})
	if r.Status != was && !e.closed {
		if !e.loading && (r.Status == Succeeded || r.Status == Failed || r.Status == Cancelled) {
			kind := "root"
			if r.ParentRunID != "" {
				kind = "child"
			}
			e.opt.Telemetry.Count("outcome/" + kind + "/" + string(r.Status))
		}
		switch r.Status {
		case Succeeded:
			e.notify(r, "Finished")
		case Failed:
			for _, s := range sum.Steps {
				if s.Status == Failed {
					e.notify(r, s.Name+" failed")
					break
				}
			}
		}
		e.autoReview(r)
	}
}

func (e *Engine) notify(r *Run, msg string) { go e.opt.Notify(e.summary(r), msg) }

// finish closes the current attempt and sets the step's state.
func finish(s *Step, status Status, errText string) {
	now := time.Now()
	s.Status, s.Error = status, errText
	if a := s.current(); a != nil && a.FinishedAt == nil {
		a.Status, a.Error, a.FinishedAt = status, errText, &now
	}
}

// launch starts an attempt at an agent or shell step.
func (e *Engine) launch(r *Run, def *workflow.Step, s *Step) {
	next := s.Next
	s.Next = nil
	a := Attempt{Reason: ReasonStart, Status: Running, StartedAt: time.Now()}
	if next != nil {
		a.Reason, a.Message = next.Reason, next.Message
	}

	var job func(ctx context.Context, emit func(harness.Event)) (harness.Result, error)
	var children []ChildRun
	var err error
	switch def.Type {
	case workflow.TypeShell:
		a.Prompt = def.Run
		job = e.shellJob(r, def)
	case workflow.TypeForeach:
		a.Prompt = fmt.Sprintf("workflow: %s\nitems: %s", def.Workflow, def.Items)
		job, children, err = e.foreachJob(r, def, s, next)
	default:
		job, err = e.agentJob(r, def, s, next, &a)
	}

	s.Status, s.Error, s.Question, s.Output, s.Fields, s.Children = Running, "", "", "", nil, children
	s.Attempts = append(s.Attempts, a)
	if err != nil {
		finish(s, Failed, upperFirst(err.Error()))
		if !errors.Is(err, errPreflight) {
			e.escalate(s)
		}
		return
	}

	n := len(s.Attempts) - 1
	key := r.ID + "/" + def.ID
	ctx, cancel := context.WithCancelCause(context.Background())
	e.cancels[key] = cancel
	settings := r.Workflow.Settings(def)
	timeout := time.Duration(settings.TimeoutMinutes) * time.Minute
	isAgent := def.Type == workflow.TypeAgent
	isForeach := def.Type == workflow.TypeForeach
	free := isAgent && e.isFree(a.Harness, a.Model)

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer cancel(nil)
		log, err := e.openLog(r.ID, def.ID, n)
		var res harness.Result
		if err == nil {
			if isAgent {
				err = e.acquire(ctx, log, free)
			}
			if err == nil {
				if isForeach {
					// Foreach steps wait for child runs that can pause for people.
					res, err = job(ctx, log.emit)
				} else {
					tctx, stop := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("Stopped after %d minutes, the time limit for this step", settings.TimeoutMinutes))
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
					res, err = job(tctx, log.emit)
					stop()
				}
				if isAgent {
					e.release(free)
				}
			}
			log.close()
		}
		e.complete(r, def, n, key, res, err)
	}()
}

func (e *Engine) isFree(harness, model string) bool {
	return e.opt.IsFree != nil && e.opt.IsFree(harness, model)
}

// acquire waits for a free agent slot. A free model also needs one of the
// smaller number of places for those. A review has no log, so l may be nil.
func (e *Engine) acquire(ctx context.Context, l *eventLog, free bool) error {
	stop := context.AfterFunc(ctx, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.slots.Broadcast()
	})
	defer stop()
	e.mu.Lock()
	defer e.mu.Unlock()
	told := false
	for (e.agents >= e.opt.MaxParallel() || free && e.free >= e.opt.MaxParallelFree()) && ctx.Err() == nil {
		if !told && l != nil {
			told = true
			go l.emit(harness.Event{Kind: harness.KindNotice, Text: "Waiting for another agent to finish"})
		}
		e.slots.Wait()
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	e.agents++
	if free {
		e.free++
	}
	return nil
}

func (e *Engine) release(free bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.agents--
	if free {
		e.free--
	}
	e.slots.Broadcast()
}

func (e *Engine) shellJob(r *Run, def *workflow.Step) func(context.Context, func(harness.Event)) (harness.Result, error) {
	dir, env := r.Workspace.Path, r.values().Env()
	if r.Workspace.Repo != "" {
		env = append(env, "WORKSPACE_REPO="+r.Workspace.Repo)
	}
	return func(ctx context.Context, emit func(harness.Event)) (harness.Result, error) {
		var mu sync.Mutex
		out := harness.OutputTail{Limit: 16000}
		line := func(l string) {
			mu.Lock()
			defer mu.Unlock()
			out.Add(l)
			out.Add("\n")
			emit(harness.Event{Kind: harness.KindText, Text: l})
		}
		before := stamps(r.Workspace, []string{def.CheckFile})
		err := harness.Exec(ctx, dir, env, []string{"bash", "-c", def.Run}, "", line, line)
		res := harness.Result{Output: strings.TrimSpace(out.String())}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("%w: the command exited with code %d", errCheck, exit.ExitCode())
		}
		if err == nil && def.CheckFile != "" {
			err = checkFileVerdict(r.Workspace, def.CheckFile, "The step", before)
		}
		return res, err
	}
}

const maxNestingDepth = 5

// loopsExhausted ends the error of a check that used up its on_fail loops.
const loopsExhausted = " without passing"

func (e *Engine) nestingDepth(runID string) int {
	depth := 0
	for id := runID; id != "" && depth <= maxNestingDepth; {
		r, ok := e.runs[id]
		if !ok || r.ParentRunID == "" {
			break
		}
		depth++
		id = r.ParentRunID
	}
	return depth
}

// foreachJob also returns the attempt's child records, for launch to put on the
// step. Only the attempt's own goroutine changes them, so when a reset drops
// them or a newer attempt brings its own, a job that is still winding down
// writes to the old records and never to the step's.
//
// Resuming keeps the children that succeeded or are still active. Caller holds
// e.mu.
func (e *Engine) foreachJob(r *Run, def *workflow.Step, s *Step, next *FollowUp) (func(context.Context, func(harness.Event)) (harness.Result, error), []ChildRun, error) {
	if e.opt.StartChild == nil {
		return nil, nil, errors.New("Triggering workflows is not configured")
	}
	if e.nestingDepth(r.ID) >= maxNestingDepth {
		return nil, nil, fmt.Errorf("Too many nested workflow runs (limit is %d)", maxNestingDepth)
	}
	vals := r.values()
	rawItems := vals.Render(def.Items)
	items := workflow.ParseItems(rawItems)
	children := make([]ChildRun, len(items))
	for i, item := range items {
		children[i] = ChildRun{Index: i + 1, Item: item, Status: Pending}
		if next == nil || next.Reason != ReasonResume || i >= len(s.Children) || s.Children[i].Item != item {
			continue
		}
		// The record can be out of date, as a child carries on by itself while
		// its parent is stopped.
		if c := e.runs[s.Children[i].RunID]; c != nil && (c.Status == Succeeded || c.Status == Running || c.Status == Waiting) {
			children[i].RunID, children[i].Title, children[i].Status = c.ID, s.Children[i].Title, c.Status
		}
	}
	// Whatever was not picked up again is about to be replaced.
	e.cancelChildren(r.ID, def.ID, children)
	parentCopy := Run{
		ID:          r.ID,
		Title:       r.Title,
		WorkflowID:  r.WorkflowID,
		Workflow:    r.Workflow,
		Inputs:      r.Inputs,
		Workspace:   r.Workspace,
		ParentRunID: r.ParentRunID,
		LaunchAgent: r.LaunchAgent,
	}

	return func(ctx context.Context, emit func(harness.Event)) (harness.Result, error) {
		if len(items) == 0 {
			emit(harness.Event{Kind: harness.KindNotice, Text: "No items found — nothing to trigger."})
			return harness.Result{Output: "No items to run."}, nil
		}

		// A restart must leave the children and their records as they are, so
		// that resuming can pick them up again.
		interrupted := func() bool { return context.Cause(ctx) == errInterrupted }
		updateStep := func(fn func([]ChildRun)) {
			e.mu.Lock()
			fn(children)
			e.save(r)
			sum := e.summary(r)
			e.mu.Unlock()
			e.opt.OnUpdate(Update{RunID: r.ID, Run: &sum})
		}

		runOne := func(i int, item string) {
			childID := children[i].RunID
			if childID != "" {
				emit(harness.Event{Kind: harness.KindNotice, Text: fmt.Sprintf("Picking up %d/%d again: %s", i+1, len(items), item)})
			} else {
				if ctx.Err() != nil {
					if !interrupted() {
						updateStep(func(cs []ChildRun) { cs[i].Status = Cancelled })
					}
					return
				}
				iv := vals
				iv.Item = item
				iv.Index = strconv.Itoa(i + 1)
				title := ""
				if def.Title != "" {
					title = strings.TrimSpace(iv.Render(def.Title))
				}
				inputs := map[string]string{}
				for k, tmpl := range def.With {
					inputs[k] = iv.Render(tmpl)
				}
				emit(harness.Event{Kind: harness.KindNotice, Text: fmt.Sprintf("Starting %d/%d: %s", i+1, len(items), item)})
				id, err := e.opt.StartChild(parentCopy, def.ID, def.Workflow, title, inputs)
				if err != nil {
					updateStep(func(cs []ChildRun) {
						cs[i].Status = Failed
						cs[i].Error = err.Error()
					})
					emit(harness.Event{Kind: harness.KindError, Text: fmt.Sprintf("Could not start %q: %s", item, err)})
					return
				}
				updateStep(func(cs []ChildRun) {
					cs[i].RunID = id
					cs[i].Title = title
					cs[i].Status = Running
				})
				childID = id
			}
			st, errMsg, waitErr := e.waitChild(ctx, childID, func(st Status) {
				updateStep(func(cs []ChildRun) {
					cs[i].Status = st
				})
			})
			if waitErr != nil {
				if interrupted() {
					return
				}
				// Usually cancelled already, unless it was only just started.
				_ = e.Cancel(childID)
				updateStep(func(cs []ChildRun) {
					cs[i].Status = Cancelled
					if errMsg != "" {
						cs[i].Error = errMsg
					}
				})
				return
			}
			updateStep(func(cs []ChildRun) {
				cs[i].Status = st
				cs[i].Error = errMsg
			})
			if st == Failed {
				emit(harness.Event{Kind: harness.KindError, Text: fmt.Sprintf("Failed %d/%d: %s (%s)", i+1, len(items), item, errMsg)})
			} else {
				emit(harness.Event{Kind: harness.KindNotice, Text: fmt.Sprintf("Finished %d/%d: %s (%s)", i+1, len(items), item, st)})
			}
		}

		if def.Parallel {
			var wg sync.WaitGroup
			for i, item := range items {
				wg.Add(1)
				go func(i int, item string) {
					defer wg.Done()
					runOne(i, item)
				}(i, item)
			}
			wg.Wait()
		} else {
			for i, item := range items {
				runOne(i, item)
			}
		}

		e.mu.Lock()
		snap := append([]ChildRun(nil), children...)
		e.mu.Unlock()

		var out strings.Builder
		failed, cancelled := 0, 0
		for _, c := range snap {
			line := fmt.Sprintf("- [%s] %s", c.Status, c.Item)
			if c.Error != "" {
				line += " — " + c.Error
			}
			if c.RunID != "" {
				line += fmt.Sprintf(" (run: %s)", c.RunID)
			}
			out.WriteString(line + "\n")
			switch c.Status {
			case Failed:
				failed++
			case Cancelled:
				cancelled++
			}
		}
		res := harness.Result{Output: strings.TrimSpace(out.String())}
		if ctx.Err() != nil {
			return res, context.Cause(ctx)
		}
		if failed > 0 {
			return res, fmt.Errorf("%d of %d triggered runs failed", failed, len(snap))
		}
		if cancelled > 0 {
			return res, fmt.Errorf("%d of %d triggered runs were cancelled", cancelled, len(snap))
		}
		return res, nil
	}, children, nil
}

func (e *Engine) waitChild(ctx context.Context, childID string, onStatus func(Status)) (Status, string, error) {
	var last Status
	for {
		e.mu.Lock()
		r, ok := e.runs[childID]
		if !ok {
			e.mu.Unlock()
			return Cancelled, "Child run was deleted", nil
		}
		st := r.Status
		var errMsg string
		if st == Failed {
			for _, d := range r.Workflow.Steps {
				if cs := r.Steps[d.ID]; cs.Status == Failed {
					errMsg = cs.Error
					break
				}
			}
		}
		ch := e.childCh
		e.mu.Unlock()
		if st != last {
			last = st
			if onStatus != nil {
				onStatus(st)
			}
		}
		if st == Succeeded || st == Failed || st == Cancelled {
			return st, errMsg, nil
		}
		select {
		case <-ctx.Done():
			return Cancelled, "", context.Cause(ctx)
		case <-ch:
		}
	}
}

func (e *Engine) resolveAgent(name, model string) (string, string) {
	if e.opt.ResolveAgent != nil {
		return e.opt.ResolveAgent(name, model)
	}
	if name == "" {
		name = "claude"
	}
	return name, model
}

func (e *Engine) agentSettings(r *Run, def *workflow.Step, s *Step) workflow.AgentSettings {
	settings := r.Workflow.Settings(def)
	choice := r.LaunchAgent
	if r.AgentOverride != nil {
		choice = r.AgentOverride
	}
	if s.AgentOverride != nil {
		choice = s.AgentOverride
	}
	if choice != nil {
		// Both fields are deliberately replaced: on a harness switch an empty
		// model means that harness's default, not the previous harness's model.
		settings.Harness, settings.Model = choice.Harness, choice.Model
	}
	settings.Harness, settings.Model = e.resolveAgent(settings.Harness, settings.Model)
	return settings
}

// onLadder turns the model "ladder" into the step's rung, which supplies both
// the harness and the model, and records the position on the attempt.
func (e *Engine) onLadder(settings *workflow.AgentSettings, s *Step, a *Attempt) error {
	if settings.Model != LadderModel {
		return nil
	}
	var ladder []AgentChoice
	if e.opt.Ladder != nil {
		ladder = e.opt.Ladder()
	}
	if len(ladder) == 0 {
		return errors.New("The model ladder is empty. Add models to it in Settings")
	}
	i := min(s.Rung, len(ladder)-1)
	settings.Harness, settings.Model = ladder[i].Harness, ladder[i].Model
	a.Rung, a.Rungs = i+1, len(ladder)
	return nil
}

// climb moves a step one rung above the one its last agent attempt ran on, and
// reports whether there was one to move to. Close must never cause a climb.
func (e *Engine) climb(s *Step) bool {
	for i := len(s.Attempts) - 1; i >= 0; i-- {
		a := &s.Attempts[i]
		if a.Reason == ReasonYolo {
			continue
		}
		if e.closed || a.Rung >= a.Rungs {
			return false
		}
		s.Rung = a.Rung // counted from 1, so this is the next one up
		return true
	}
	return false
}

// escalate reopens a failed ladder attempt on the next rung. The new agent has
// no conversation to carry on, so it is told again what the failed one was
// asked to do.
func (e *Engine) escalate(s *Step) bool {
	if !e.climb(s) {
		return false
	}
	failed := s.current()
	msg := fmt.Sprintf("The previous agent (%s, %s) failed: %s", failed.Harness, failed.Model, tail(failed.Error, 4000))
	for i := len(s.Attempts) - 1; i >= 0; i-- {
		a := &s.Attempts[i]
		if a.Reason == ReasonYolo || a.Reason == ReasonEscalate {
			continue
		}
		switch {
		case a.Reason == ReasonResume && a.Message != "":
			msg += "\n\nIt had also been told:\n\n" + a.Message
		case a.Reason != ReasonStart && a.Reason != ReasonResume:
			msg += "\n\nIt had been asked this:\n\n" + FollowUp{Reason: a.Reason, Message: a.Message}.prompt()
		}
		break
	}
	s.Status, s.Next = Pending, &FollowUp{Reason: ReasonEscalate, Message: msg, Climbed: true}
	return true
}

func (e *Engine) agentJob(r *Run, def *workflow.Step, s *Step, next *FollowUp, a *Attempt) (func(context.Context, func(harness.Event)) (harness.Result, error), error) {
	settings := e.agentSettings(r, def, s)
	err := e.onLadder(&settings, s, a)
	a.Harness, a.Model = settings.Harness, settings.Model
	if err != nil {
		return nil, err
	}
	h, err := e.opt.Harness(settings.Harness)
	if err != nil {
		return nil, err
	}
	req := harness.Request{
		Dir: r.Workspace.Path, System: systemPrompt, Model: settings.Model, Effort: settings.Effort,
		Permissions: settings.Permissions, Integrations: settings.Integrations,
		FailFast: a.Rung < a.Rungs,
	}
	contractText := ""
	doNotLoad := def.DoNotLoad
	var parsedContract *workflow.Contract
	if def.Contract != "" {
		raw, err := r.Workspace.ReadFile(def.Contract)
		if err != nil {
			return nil, fmt.Errorf("%w: contract %s: %w", errPreflight, def.Contract, err)
		}
		if !utf8.Valid(raw) {
			return nil, fmt.Errorf("%w: contract %s is not valid UTF-8", errPreflight, def.Contract)
		}
		contract := workflow.ParseContract(def.Contract, string(raw))
		parsedContract = &contract
		contractText = contract.Text
		doNotLoad = mergeStrings(def.DoNotLoad, contract.DoNotLoad)
	}
	if err := checkInputs(r.Workspace, def, parsedContract); err != nil {
		return func(ctx context.Context, emit func(harness.Event)) (harness.Result, error) {
			emit(harness.Event{Kind: harness.KindError, Text: err.Error()})
			return harness.Result{}, err
		}, nil
	}
	ctxEntries, err := r.stepContextEntries(def, time.Now())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPreflight, err)
	}
	ctxPrompt, ctxSources := buildContextPrompt(def, ctxEntries)
	start, startSources := r.buildStartPrompt(def, contractText, doNotLoad)
	// What to send when the step has no conversation to carry on.
	fresh, freshSources := ctxPrompt, ctxSources
	if def.Session != "" {
		earlier := "Earlier in this task you reported:\n\n" + r.Steps[def.Session].Output + "\n\n"
		fresh += earlier
		freshSources = append(freshSources, makeContextSource("handover", def.Session, earlier))
	}
	fresh += start
	freshSources = append(freshSources, startSources...)
	var sources []ContextSource // of req.Prompt, bar what the attempt is told about earlier ones
	switch {
	case next == nil:
		req.Prompt, sources = fresh, freshSources
		if def.Session != "" {
			fromDef, from := r.Workflow.Step(def.Session), r.Steps[def.Session]
			if session := r.sessionFor(fromDef, from, settings.Harness, a.Rung); h.Resumes() && session != "" {
				req.SessionID, req.Fork, req.Prompt, sources = session, true, start, startSources
			}
		}
	default:
		session := ""
		if !next.Climbed {
			session = r.sessionFor(def, s, settings.Harness, a.Rung)
		}
		if h.Resumes() && session != "" {
			req.SessionID, req.Prompt = session, next.prompt()
			if next.Reason == ReasonResume {
				// The session may have ended before its first prompt was saved.
				req.Prompt += "\n\nFor reference, this was your task:\n\n" + ctxPrompt + start
				sources = slices.Concat(ctxSources, startSources)
			}
			if def.CheckFile != "" {
				req.Prompt += fmt.Sprintf("\n\nWrite your check verdict to %s again when you finish, even if it has not changed.", def.CheckFile)
			}
		} else {
			activity := ""
			if lastOutput(s) == "" {
				activity = e.activityTail(r.ID, def.ID, len(s.Attempts)-1)
			}
			req.Prompt, sources = handoverPrompt(fresh, *next, lastOutput(s), activity), freshSources
		}
	}
	a.Prompt = req.Prompt
	a.Context = attemptManifest(req.System, req.Prompt, sources, settings.ContextBudget, declaredReads(def, parsedContract), doNotLoad)
	if a.Context.OverBudget && settings.BudgetAction == "fail" {
		err := fmt.Errorf("%w: %s", errPreflight, formatBudgetSummary(a.Context))
		return func(ctx context.Context, emit func(harness.Event)) (harness.Result, error) {
			emit(harness.Event{Kind: harness.KindError, Text: err.Error()})
			return harness.Result{}, err
		}, nil
	}
	manifest := *a.Context
	n := len(s.Attempts) // the index this attempt is about to take

	var notices []string
	if manifest.OverBudget {
		notices = append(notices, upperFirst(formatBudgetSummary(&manifest)))
	}
	for _, c := range ctxEntries {
		if c.Overdue != "" {
			notices = append(notices, fmt.Sprintf("Context file %s was due for review on %s", c.Path, c.Overdue))
		}
	}

	return func(ctx context.Context, emit func(harness.Event)) (harness.Result, error) {
		for _, text := range notices {
			emit(harness.Event{Kind: harness.KindNotice, Text: text})
		}
		var err error
		if req.BudgetUSD, err = e.budgetFor(r, settings.BudgetUSD); err != nil {
			return harness.Result{}, err
		}
		if req.SessionID != "" {
			e.mu.Lock()
			req.Earlier = r.sessionSpend(req.SessionID)
			e.mu.Unlock()
		}
		before := stamps(r.Workspace, append([]string{def.CheckFile}, def.Produces...))
		var tools []harness.Event
		res, err := h.Run(ctx, req, func(ev harness.Event) {
			if ev.Kind == harness.KindTool {
				tools = append(tools, ev)
			}
			if ev.Kind == harness.KindSession {
				e.mu.Lock()
				defer e.mu.Unlock()
				// Saved at once, so a crash can still be resumed, and
				// published, as the page shows it.
				s.Attempts[n].SessionID = ev.Text
				e.changed(r, r.Status)
				return
			}
			if ev.Kind == harness.KindModel {
				e.addModel(r, s, n, ev.Text)
				return
			}
			emit(ev)
		})
		if reads := extractActualReads(tools, r.Workspace.Path); len(reads) > 0 {
			read := manifest
			read.ActualRead = reads
			computeDrift(&read)
			e.mu.Lock()
			s.Attempts[n].Context = &read
			e.mu.Unlock()
		}
		if err != nil || question(res.Output) != "" {
			return res, err
		}
		for _, p := range def.Produces {
			if !r.Workspace.Exists(p) {
				return res, fmt.Errorf("The agent finished without creating %s", p)
			}
			if before.untouched(r.Workspace, p) {
				emit(harness.Event{Kind: harness.KindNotice, Text: p + " was already there, and this attempt did not change it"})
			}
		}
		if def.Verdict {
			pass, ok := verdict(res.Output)
			if !ok {
				return res, errors.New("The agent finished without giving a verdict")
			}
			if !pass {
				return res, fmt.Errorf("%w: the verdict was FAIL", errCheck)
			}
		}
		if def.CheckFile != "" {
			if err := checkFileVerdict(r.Workspace, def.CheckFile, "The agent", before); err != nil {
				return res, err
			}
		}
		return res, nil
	}, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

func mergeStrings(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			if item == "" || seen[item] {
				continue
			}
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}

// fileStamps holds what files looked like before an attempt, to tell its own
// work from what was already there.
type fileStamps map[string]os.FileInfo

func stamps(ws workspace.Workspace, paths []string) fileStamps {
	out := fileStamps{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if info, err := ws.Stat(p); err == nil {
			out[p] = info
		}
	}
	return out
}

// untouched reports whether a file is as it was before the attempt. A folder
// never counts, as its own times say little about its contents.
func (f fileStamps) untouched(ws workspace.Workspace, path string) bool {
	was, ok := f[path]
	if !ok || was.IsDir() {
		return false
	}
	now, err := ws.Stat(path)
	return err == nil && os.SameFile(was, now) && was.ModTime().Equal(now.ModTime()) && was.Size() == now.Size()
}

func checkFileVerdict(ws workspace.Workspace, path, who string, before fileStamps) error {
	raw, err := ws.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s finished without writing check file %s", who, path)
	}
	if before.untouched(ws, path) {
		return fmt.Errorf("%s finished without writing check file %s. What it holds is from before this attempt", who, path)
	}
	pass, reason, err := workflow.ParseCheckFile(string(raw))
	if err != nil {
		return fmt.Errorf("check file %s: %w", path, err)
	}
	if !pass {
		if reason == "" {
			return fmt.Errorf("%w: %s reported fail", errCheck, path)
		}
		return fmt.Errorf("%w: %s", errCheck, reason)
	}
	return nil
}

// addModel records a model that answered in attempt n, and publishes it.
func (e *Engine) addModel(r *Run, s *Step, n int, model string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s.Attempts[n].Models = append(s.Attempts[n].Models, model)
	e.changed(r, r.Status)
}

func lastOutput(s *Step) string {
	for i := len(s.Attempts) - 1; i >= 0; i-- {
		if s.Attempts[i].Reason != ReasonYolo && s.Attempts[i].Output != "" {
			return s.Attempts[i].Output
		}
	}
	return ""
}

// activityTail recovers useful context when an attempt failed before producing
// a final response. Only recorded text is included, and the result is bounded.
func (e *Engine) activityTail(run, step string, attempt int) string {
	const limit = 12000
	var text string
	for n := attempt; n >= 0 && text == ""; n-- {
		f, err := os.Open(eventPath(e.runDir(run), step, n))
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 1024*1024)
		for scanner.Scan() {
			var ev harness.Event
			if json.Unmarshal(scanner.Bytes(), &ev) != nil || strings.TrimSpace(ev.Text) == "" {
				continue
			}
			switch ev.Kind {
			case harness.KindText, harness.KindTool, harness.KindNotice, harness.KindError:
				if ev.Kind == harness.KindTool {
					text += ev.Tool + ": " + ev.Text + "\n"
				} else {
					text += ev.Text + "\n"
				}
				text = tail(text, limit)
			}
		}
		f.Close()
	}
	return strings.TrimSpace(text)
}

// complete records the end of attempt n and decides what happens next.
func (e *Engine) complete(r *Run, def *workflow.Step, n int, key string, res harness.Result, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := r.Steps[def.ID]
	a := &s.Attempts[n]
	a.Output, a.CostUSD, a.Turns, a.Denials = res.Output, res.CostUSD, res.Turns, res.Denials
	a.Usage, a.Session = res.Usage, res.Session
	if res.CostUSD != 0 {
		e.publishAncestors(r)
	}
	if res.SessionID != "" {
		a.SessionID = res.SessionID
	}
	if a.FinishedAt != nil {
		// The attempt was abandoned by a cancel or reset, which has already
		// set the step's state. Keep only the record.
		e.save(r)
		return
	}
	delete(e.cancels, key)
	was := r.Status
	s.Output = res.Output

	if err == nil {
		if q := question(res.Output); q != "" && def.Type == workflow.TypeAgent {
			finish(s, Waiting, "")
			s.Question = q
			if r.Yolo {
				e.advance(r)
			} else {
				e.changed(r, was)
				e.notify(r, def.Name+" has a question")
			}
			return
		}
		finish(s, Succeeded, "")
		s.Loops = 0
		e.advance(r)
		return
	}

	msg := strings.TrimPrefix(err.Error(), errCheck.Error()+": ")
	finish(s, Failed, upperFirst(msg))
	a.Judged = def.Type == workflow.TypeAgent && errors.Is(err, errCheck)
	if errors.Is(err, errCheck) && def.OnFail != nil {
		if s.Loops < def.OnFail.Max {
			e.opt.Telemetry.Count("check/retry")
			s.Loops++
			e.sendBack(r, def.OnFail.Retry, FollowUp{Reason: ReasonCheck, Message: fmt.Sprintf(
				"The later step %q failed (%s). This is fix %d of at most %d. Its output:\n\n%s",
				def.Name, msg, s.Loops, def.OnFail.Max, tail(res.Output, 12000)),
				Climbed: e.climb(r.Steps[def.OnFail.Retry])})
			e.advance(r)
			return
		}
		s.Error += fmt.Sprintf(". Sent back for fixes %d times"+loopsExhausted, s.Loops)
	}
	// A FAIL verdict is the judge doing its job, not a reason to replace it.
	// A stronger model would only spend more past a spending limit.
	if def.Type == workflow.TypeAgent && !errors.Is(err, errCheck) && !errors.Is(err, errPreflight) && !errors.Is(err, harness.ErrBudget) {
		e.escalate(s)
	}
	e.advance(r)
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// sendBack reopens a step with a follow-up, and resets everything after it.
func (e *Engine) sendBack(r *Run, id string, next FollowUp) {
	e.reset(r, id, false)
	r.Steps[id].Next = &next
}

// reset reopens a step and everything after it. With keepChildren, the runs that
// a for-each step id started are left for its next attempt to pick up.
func (e *Engine) reset(r *Run, id string, keepChildren bool) {
	for _, d := range append([]string{id}, r.Workflow.Descendants(id)...) {
		s := r.Steps[d]
		e.stop(r, d, errors.New("Stopped because an earlier step was reopened"))
		s.Status, s.Output, s.Error, s.Question, s.Fields, s.Next, s.DecidedBy = Pending, "", "", "", nil, nil, ""
		if d != id || !keepChildren {
			e.cancelChildren(r.ID, d, nil)
			s.Children = nil
		}
	}
}

// stop cancels a step's current attempt, if it has one.
func (e *Engine) stop(r *Run, id string, cause error) {
	key := r.ID + "/" + id
	if cancel, ok := e.cancels[key]; ok {
		finish(r.Steps[id], Cancelled, cause.Error())
		cancel(cause)
		delete(e.cancels, key)
	}
}

// act finds a run and step, applies fn, and moves the run on.
func (e *Engine) act(runID, stepID string, fn func(*Run, *workflow.Step, *Step) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[runID]
	if !ok {
		return ErrNotFound
	}
	def := r.Workflow.Step(stepID)
	if def == nil {
		return ErrNotFound
	}
	if err := fn(r, def, r.Steps[stepID]); err != nil {
		return err
	}
	e.advance(r)
	return nil
}

func (r *Run) clearLoops() {
	for _, s := range r.Steps {
		s.Loops = 0
	}
}

// Approve completes a handoff with an optional comment and its form values.
func (e *Engine) Approve(runID, stepID, comment string, fields map[string]string) error {
	return e.act(runID, stepID, func(r *Run, def *workflow.Step, s *Step) error {
		if def.Type != workflow.TypeHandoff || s.Status != Waiting {
			return errors.New("This handoff is not waiting for a decision")
		}
		values, err := workflow.CheckValues(def.Fields, fields)
		if err != nil {
			return err
		}
		now := time.Now()
		s.Status, s.Output, s.Fields, s.DecidedBy = Succeeded, strings.TrimSpace(comment), values, "person"
		s.Attempts = append(s.Attempts, Attempt{Reason: "approved", Message: s.Output, Status: Succeeded, StartedAt: now, FinishedAt: &now})
		return nil
	})
}

// Revise sends the work behind a handoff back with feedback.
func (e *Engine) Revise(runID, stepID, feedback string) error {
	return e.act(runID, stepID, func(r *Run, def *workflow.Step, s *Step) error {
		if def.Type != workflow.TypeHandoff || s.Status != Waiting {
			return errors.New("This handoff is not waiting for a decision")
		}
		if def.Revise == "" {
			return errors.New("This handoff has no step to send work back to")
		}
		if strings.TrimSpace(feedback) == "" {
			return errors.New("Say what should change")
		}
		now := time.Now()
		s.Attempts = append(s.Attempts, Attempt{Reason: "revised", Message: feedback, Status: Succeeded, StartedAt: now, FinishedAt: &now})
		r.clearLoops()
		e.sendBack(r, def.Revise, FollowUp{Reason: ReasonFeedback, Message: feedback})
		return nil
	})
}

// Answer replies to an agent's question.
func (e *Engine) Answer(runID, stepID, answer string) error {
	return e.act(runID, stepID, func(r *Run, def *workflow.Step, s *Step) error {
		if s.Question == "" {
			return errors.New("This step has not asked anything")
		}
		if strings.TrimSpace(answer) == "" {
			return errors.New("Write an answer")
		}
		s.Status, s.Question, s.Next = Pending, "", &FollowUp{Reason: ReasonAnswer, Message: answer}
		return nil
	})
}

// ContinueOptions optionally changes the harness or model used by a stopped
// agent step. Nil fields leave the existing choice alone. All applies the new
// choice to future agent attempts throughout the run.
type ContinueOptions struct {
	Harness *string
	Model   *string
	All     bool
}

// Rerun reopens a step that has finished. With keep set the agent continues its
// session, guided by message, and a for-each that did not succeed keeps the child
// runs that did or are still active; otherwise the step starts again from scratch.
func (e *Engine) Rerun(runID, stepID string, keep bool, message string) error {
	return e.rerun(runID, stepID, keep, message, nil)
}

// Continue picks up a stopped agent, optionally with another harness or model.
func (e *Engine) Continue(runID, stepID, message string, opt ContinueOptions) error {
	return e.rerun(runID, stepID, true, message, &opt)
}

func (e *Engine) rerun(runID, stepID string, keep bool, message string, opt *ContinueOptions) error {
	return e.act(runID, stepID, func(r *Run, def *workflow.Step, s *Step) error {
		if s.Status == Running {
			return errors.New("This step is still running")
		}
		if !e.ready(r, def) {
			return errors.New("The steps before this one have not finished")
		}
		if opt != nil {
			if def.Type != workflow.TypeAgent || (s.Status != Failed && s.Status != Cancelled) {
				return errors.New("Only a failed or cancelled agent step can be continued with new settings")
			}
			if opt.Harness != nil || opt.Model != nil {
				settings := e.agentSettings(r, def, s)
				choice := AgentChoice{Harness: settings.Harness, Model: settings.Model}
				if opt.Harness != nil {
					choice.Harness = strings.TrimSpace(*opt.Harness)
					choice.Model = "" // never inherit a model across a harness choice
					if choice.Harness == "" {
						return errors.New("Choose a harness")
					}
				}
				if opt.Model != nil {
					choice.Model = strings.TrimSpace(*opt.Model)
				}
				resolvedHarness, _ := e.resolveAgent(choice.Harness, choice.Model)
				if _, err := e.opt.Harness(resolvedHarness); err != nil {
					return err // validate before resetting or saving any choice
				}
				choice.Harness = resolvedHarness
				if opt.All {
					r.AgentOverride = &choice
					for _, other := range r.Steps {
						other.AgentOverride = nil
					}
				} else {
					s.AgentOverride = &choice
				}
			}
		}
		r.clearLoops()
		interrupted := s.Status != Succeeded
		last := s.current()
		unstarted := last != nil && strings.HasPrefix(last.Error, capReached)
		resumeEach := keep && interrupted && def.Type == workflow.TypeForeach
		e.reset(r, stepID, resumeEach)
		if !keep {
			s.Rung = 0
		}
		if resumeEach {
			s.Next = &FollowUp{Reason: ReasonResume, Message: message}
		}
		if keep && def.Type == workflow.TypeAgent {
			s.Next = &FollowUp{Reason: ReasonFeedback, Message: message}
			if interrupted || strings.TrimSpace(message) == "" {
				s.Next.Reason = ReasonResume
			}
			// The cap stopped the last attempt before the agent saw what it
			// was for, so ask that again.
			if unstarted && last.Reason != ReasonStart {
				s.Next = &FollowUp{Reason: last.Reason, Message: strings.TrimSpace(last.Message + "\n\n" + message), Climbed: last.Reason == ReasonEscalate}
			} else if unstarted && strings.TrimSpace(message) == "" {
				s.Next = nil
			}
		}
		r.revive()
		return nil
	})
}

// revive reopens cancelled steps, so a cancelled run can carry on.
func (r *Run) revive() {
	for _, s := range r.Steps {
		if s.Status == Cancelled {
			s.Status, s.Error = Pending, ""
		}
	}
}

// Accept marks a failed step as done, so the run can continue.
func (e *Engine) Accept(runID, stepID string) error {
	return e.act(runID, stepID, func(r *Run, def *workflow.Step, s *Step) error {
		if s.Status != Failed {
			return errors.New("Only a failed step can be accepted as it is")
		}
		s.Status, s.Error = Succeeded, ""
		r.revive()
		return nil
	})
}

// Cancel stops everything a run is doing.
func (e *Engine) Cancel(runID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[runID]
	if !ok {
		return ErrNotFound
	}
	if r.Status != Running && r.Status != Waiting {
		return errors.New("This run has already finished")
	}
	e.cancelRun(r)
	return nil
}

// cancelChildren cancels the active runs a for-each step started, except those
// in keep. After a restart no job is waiting for them, so this cannot be left
// to the step's job. Caller holds e.mu.
func (e *Engine) cancelChildren(runID, step string, keep []ChildRun) {
	for _, c := range e.runs {
		if c.ParentRunID == runID && c.ParentStep == step && !slices.ContainsFunc(keep, func(k ChildRun) bool { return k.RunID == c.ID }) {
			e.cancelRun(c)
		}
	}
}

// cancelRun cancels a run, if it is active, and its descendants. A restart can
// leave them active under a run that has failed. Caller holds e.mu.
func (e *Engine) cancelRun(r *Run) {
	for id := range r.Steps {
		e.cancelChildren(r.ID, id, nil)
	}
	if r.Status != Running && r.Status != Waiting {
		return
	}
	was := r.Status
	for id, s := range r.Steps {
		e.stop(r, id, errCancelled)
		if s.Status == Pending || s.Status == Waiting {
			s.Status, s.Question = Cancelled, ""
		}
	}
	e.changed(r, was)
}

// Delete removes a finished run's record and its worktree, including uncommitted
// work. Projects are kept.
func (e *Engine) Delete(runID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[runID]
	if !ok {
		return ErrNotFound
	}
	if r.Status == Running || r.Status == Waiting {
		return errors.New("Cancel the run before deleting it")
	}
	if err := r.Workspace.RemoveWorktree(); err != nil {
		return fmt.Errorf("Could not delete the worktree at %s: %w", r.Workspace.Path, err)
	}
	if err := e.keepScores(r); err != nil {
		return fmt.Errorf("Could not keep the run's scores: %w", err)
	}
	if err := os.RemoveAll(e.runDir(runID)); err != nil {
		return err
	}
	delete(e.runs, runID)
	if cancel, ok := e.cancels[reviewKey(runID)]; ok {
		cancel(errCancelled)
	}
	e.opt.OnUpdate(Update{RunID: runID, Deleted: true})
	e.publishAncestors(r)
	return nil
}

// List returns all runs, newest first.
func (e *Engine) List() []Summary {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Summary, 0, len(e.runs))
	spend := e.spend()
	for _, r := range e.runs {
		s := r.summary()
		s.CostUSD = spend[r.ID]
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// Get returns a run as JSON, so that callers never share live state. It adds how
// many changes people asked for.
func (e *Engine) Get(id string) (json.RawMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[id]
	if !ok {
		return nil, ErrNotFound
	}
	asked, _ := r.requests()
	return json.Marshal(struct {
		*Run
		Requests int `json:"requests"`
	}{r, len(asked)})
}

func (e *Engine) Workspace(id string) (workspace.Workspace, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[id]
	if !ok {
		return workspace.Workspace{}, ErrNotFound
	}
	return r.Workspace, nil
}

// Session returns the harness and session id of an attempt that recorded one.
// Attempts from before the harness was recorded were Claude's.
func (e *Engine) Session(run, step string, attempt int) (harness, session string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[run]
	if !ok || r.Steps[step] == nil || attempt < 0 || attempt >= len(r.Steps[step].Attempts) {
		return "", "", ErrNotFound
	}
	a := r.Steps[step].Attempts[attempt]
	if a.SessionID == "" {
		return "", "", errors.New("This attempt has no session to take over")
	}
	if a.Harness == "" {
		return "claude", a.SessionID, nil
	}
	return a.Harness, a.SessionID, nil
}

// eventLog appends an attempt's events to disk and sends them to listeners.
type eventLog struct {
	e       *Engine
	mu      sync.Mutex
	f       *os.File
	run     string
	step    string
	attempt int
	seq     int
	bytes   int
	full    bool
}

// Bound both the number of events and the total recorded bytes per attempt.
const maxEvents = 20000
const maxEventLogBytes = 16 * 1024 * 1024
const maxEventField = 16 * 1024

func limitEventField(s string) string {
	const suffix = " [truncated]"
	if len(s) > maxEventField {
		return s[:maxEventField-len(suffix)] + suffix
	}
	return s
}

func eventPath(runDir, step string, attempt int) string {
	return filepath.Join(runDir, "events", fmt.Sprintf("%s.%d.jsonl", step, attempt))
}

func (e *Engine) openLog(run, step string, attempt int) (*eventLog, error) {
	f, err := os.Create(eventPath(e.runDir(run), step, attempt))
	return &eventLog{e: e, f: f, run: run, step: step, attempt: attempt}, err
}

func (l *eventLog) emit(ev harness.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil || l.full {
		return
	}
	l.seq++
	ev.Seq, ev.At = l.seq, time.Now()
	ev.Text, ev.Detail = limitEventField(ev.Text), limitEventField(ev.Detail)
	ev.Tool, ev.CallID = limitEventField(ev.Tool), limitEventField(ev.CallID)
	b, _ := json.Marshal(ev)
	if l.seq == maxEvents || l.bytes+len(b)+1 > maxEventLogBytes {
		l.full = true
		ev = harness.Event{Seq: l.seq, At: ev.At, Kind: harness.KindNotice, Text: "Too much output. The rest is not recorded."}
		b, _ = json.Marshal(ev)
	}
	l.bytes += len(b) + 1
	if _, err := l.f.Write(append(b, '\n')); err != nil {
		log.Printf("could not record an event: %v", err)
	}
	l.e.opt.OnUpdate(Update{RunID: l.run, Step: l.step, Attempt: l.attempt, Event: &ev})
}

func (l *eventLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.f.Close()
	l.f = nil
}

// Events returns the recorded events of an attempt.
func (e *Engine) Events(run, step string, attempt int) ([]json.RawMessage, error) {
	e.mu.Lock()
	r, ok := e.runs[run]
	ok = ok && r.Steps[step] != nil
	e.mu.Unlock()
	if !ok {
		return nil, ErrNotFound
	}
	out := []json.RawMessage{}
	f, err := os.Open(eventPath(e.runDir(run), step, attempt))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	for {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			return out, nil // a partial last line is still being written
		}
		out = append(out, json.RawMessage(line))
	}
}
