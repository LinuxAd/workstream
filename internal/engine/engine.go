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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LinuxAd/multi-tasker/internal/harness"
	"github.com/LinuxAd/multi-tasker/internal/workflow"
	"github.com/LinuxAd/multi-tasker/internal/workspace"
)

var (
	ErrNotFound    = errors.New("not found")
	errInterrupted = errors.New("Interrupted because Workstream stopped. Continue to pick up where it left off.")
	errCancelled   = errors.New("Cancelled")
	errCheck       = errors.New("check failed")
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
	Dir         string // holds one directory per run
	Harness     func(name string) (harness.Harness, error)
	MaxParallel func() int
	OnUpdate    func(Update)
	// Notify is called when a run starts to need a person, or ends.
	Notify func(run Summary, message string)
}

type Engine struct {
	opt Options

	mu      sync.Mutex
	runs    map[string]*Run
	cancels map[string]context.CancelCauseFunc // "run/step" -> cancel the current attempt
	agents  int                                // agent attempts holding a slot
	slots   *sync.Cond
	closed  bool
	wg      sync.WaitGroup
}

func New(opt Options) (*Engine, error) {
	e := &Engine{opt: opt, runs: map[string]*Run{}, cancels: map[string]context.CancelCauseFunc{}}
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
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.runs {
		if r.Status == Running {
			e.advance(r) // a step may have finished just before the stop
		}
	}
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
func (e *Engine) Start(id, title, workflowID string, w *workflow.Workflow, inputs map[string]string, ws workspace.Workspace) error {
	now := time.Now()
	r := &Run{
		ID: id, Title: title, WorkflowID: workflowID, Workflow: w, Inputs: inputs, Workspace: ws,
		CreatedAt: now, Steps: map[string]*Step{},
	}
	for _, s := range w.Steps {
		r.Steps[s.ID] = &Step{Status: Pending, Attempts: []Attempt{}}
	}
	if err := os.MkdirAll(filepath.Join(e.runDir(id), "events"), 0o700); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.runs[id] = r
	e.advance(r)
	return nil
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
			if s.Status != Pending || !e.ready(r, def) {
				continue
			}
			changed = true
			switch {
			case !r.values().Test(def.When):
				s.Status = Skipped
			case def.Type == workflow.TypeHandoff:
				s.Status = Waiting
				asked[def.ID] = true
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
	sum := r.summary()
	e.opt.OnUpdate(Update{RunID: r.ID, Run: &sum})
	if r.Status != was && !e.closed {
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
	}
}

func (e *Engine) notify(r *Run, msg string) { go e.opt.Notify(r.summary(), msg) }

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
	var err error
	if def.Type == workflow.TypeShell {
		a.Prompt = def.Run
		job = e.shellJob(r, def)
	} else {
		job, err = e.agentJob(r, def, s, next, &a)
	}

	s.Status, s.Error, s.Question, s.Output, s.Fields = Running, "", "", "", nil
	s.Attempts = append(s.Attempts, a)
	if err != nil {
		finish(s, Failed, err.Error())
		return
	}

	n := len(s.Attempts) - 1
	key := r.ID + "/" + def.ID
	ctx, cancel := context.WithCancelCause(context.Background())
	e.cancels[key] = cancel
	settings := r.Workflow.Settings(def)
	timeout := time.Duration(settings.TimeoutMinutes) * time.Minute
	isAgent := def.Type == workflow.TypeAgent

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer cancel(nil)
		log, err := e.openLog(r.ID, def.ID, n)
		var res harness.Result
		if err == nil {
			defer log.close()
			if isAgent {
				err = e.acquire(ctx, log)
			}
			if err == nil {
				tctx, stop := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("Stopped after %d minutes, the time limit for this step", settings.TimeoutMinutes))
				res, err = job(tctx, log.emit)
				stop()
				if isAgent {
					e.release()
				}
			}
		}
		e.complete(r, def, n, key, res, err)
	}()
}

// acquire waits for a free agent slot.
func (e *Engine) acquire(ctx context.Context, l *eventLog) error {
	stop := context.AfterFunc(ctx, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.slots.Broadcast()
	})
	defer stop()
	e.mu.Lock()
	defer e.mu.Unlock()
	told := false
	for e.agents >= e.opt.MaxParallel() && ctx.Err() == nil {
		if !told {
			told = true
			go l.emit(harness.Event{Kind: harness.KindNotice, Text: "Waiting for another agent to finish"})
		}
		e.slots.Wait()
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	e.agents++
	return nil
}

func (e *Engine) release() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.agents--
	e.slots.Broadcast()
}

func (e *Engine) shellJob(r *Run, def *workflow.Step) func(context.Context, func(harness.Event)) (harness.Result, error) {
	dir, env := r.Workspace.Path, r.values().Env()
	return func(ctx context.Context, emit func(harness.Event)) (harness.Result, error) {
		var mu sync.Mutex
		var out strings.Builder
		line := func(l string) {
			mu.Lock()
			defer mu.Unlock()
			out.WriteString(l + "\n")
			emit(harness.Event{Kind: harness.KindText, Text: l})
		}
		err := harness.Exec(ctx, dir, env, []string{"bash", "-c", def.Run}, "", line, line)
		res := harness.Result{Output: tail(strings.TrimSpace(out.String()), 16000)}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("%w: the command exited with code %d", errCheck, exit.ExitCode())
		}
		return res, err
	}
}

func (e *Engine) agentJob(r *Run, def *workflow.Step, s *Step, next *FollowUp, a *Attempt) (func(context.Context, func(harness.Event)) (harness.Result, error), error) {
	settings := r.Workflow.Settings(def)
	h, err := e.opt.Harness(settings.Harness)
	if err != nil {
		return nil, err
	}
	req := harness.Request{
		Dir: r.Workspace.Path, System: systemPrompt, Model: settings.Model, Effort: settings.Effort,
		Permissions: settings.Permissions, BudgetUSD: settings.BudgetUSD,
	}
	start := r.startPrompt(def)
	switch {
	case next == nil:
		req.Prompt = start
		if def.Session != "" {
			from := r.Steps[def.Session]
			if h.Resumes() && from.session() != "" {
				req.SessionID, req.Fork = from.session(), true
			} else {
				req.Prompt = "Earlier in this task you reported:\n\n" + from.Output + "\n\n" + start
			}
		}
	case h.Resumes() && s.session() != "":
		req.SessionID, req.Prompt = s.session(), next.prompt()
		if next.Reason == ReasonResume {
			// The session may have ended before its first prompt was saved.
			req.Prompt += "\n\nFor reference, this was your task:\n\n" + start
		}
	default:
		req.Prompt = start + "\n\nYou have already worked on this."
		if last := lastOutput(s); last != "" {
			req.Prompt += " You reported:\n\n" + last
		}
		req.Prompt += "\n\n" + next.prompt()
	}
	a.Prompt = req.Prompt
	n := len(s.Attempts) // the index this attempt is about to take

	return func(ctx context.Context, emit func(harness.Event)) (harness.Result, error) {
		res, err := h.Run(ctx, req, func(ev harness.Event) {
			if ev.Kind == harness.KindSession {
				e.mu.Lock()
				defer e.mu.Unlock()
				// Saved at once, so a crash can still be resumed.
				s.Attempts[n].SessionID = ev.Text
				e.save(r)
				return
			}
			emit(ev)
		})
		if err != nil || question(res.Output) != "" {
			return res, err
		}
		for _, p := range def.Produces {
			if !r.Workspace.Exists(p) {
				return res, fmt.Errorf("The agent finished without creating %s", p)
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
		return res, nil
	}, nil
}

func lastOutput(s *Step) string {
	for i := len(s.Attempts) - 1; i >= 0; i-- {
		if s.Attempts[i].Output != "" {
			return s.Attempts[i].Output
		}
	}
	return ""
}

// complete records the end of attempt n and decides what happens next.
func (e *Engine) complete(r *Run, def *workflow.Step, n int, key string, res harness.Result, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := r.Steps[def.ID]
	a := &s.Attempts[n]
	a.Output, a.CostUSD, a.Turns, a.Denials = res.Output, res.CostUSD, res.Turns, res.Denials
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
			e.changed(r, was)
			e.notify(r, def.Name+" has a question")
			return
		}
		finish(s, Succeeded, "")
		s.Loops = 0
		e.advance(r)
		return
	}

	msg := strings.TrimPrefix(err.Error(), errCheck.Error()+": ")
	finish(s, Failed, upperFirst(msg))
	if errors.Is(err, errCheck) && def.OnFail != nil {
		if s.Loops < def.OnFail.Max {
			s.Loops++
			e.sendBack(r, def.OnFail.Retry, FollowUp{ReasonCheck, fmt.Sprintf(
				"The later step %q failed (%s). This is fix %d of at most %d. Its output:\n\n%s",
				def.Name, msg, s.Loops, def.OnFail.Max, tail(res.Output, 12000))})
			e.advance(r)
			return
		}
		s.Error += fmt.Sprintf(". Sent back for fixes %d times without passing", s.Loops)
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
	e.reset(r, id)
	r.Steps[id].Next = &next
}

func (e *Engine) reset(r *Run, id string) {
	for _, d := range append([]string{id}, r.Workflow.Descendants(id)...) {
		s := r.Steps[d]
		e.stop(r, d, errors.New("Stopped because an earlier step was reopened"))
		s.Status, s.Output, s.Error, s.Question, s.Fields, s.Next = Pending, "", "", "", nil, nil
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
		s.Status, s.Output, s.Fields = Succeeded, strings.TrimSpace(comment), values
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
		e.sendBack(r, def.Revise, FollowUp{ReasonFeedback, feedback})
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
		s.Status, s.Question, s.Next = Pending, "", &FollowUp{ReasonAnswer, answer}
		return nil
	})
}

// Rerun reopens a step that has finished. With keep set the agent continues its
// session, guided by message; otherwise the step starts again from scratch.
func (e *Engine) Rerun(runID, stepID string, keep bool, message string) error {
	return e.act(runID, stepID, func(r *Run, def *workflow.Step, s *Step) error {
		if s.Status == Running {
			return errors.New("This step is still running")
		}
		if !e.ready(r, def) {
			return errors.New("The steps before this one have not finished")
		}
		r.clearLoops()
		interrupted := s.Status != Succeeded
		e.reset(r, stepID)
		if keep && def.Type == workflow.TypeAgent {
			s.Next = &FollowUp{ReasonFeedback, message}
			if interrupted || strings.TrimSpace(message) == "" {
				s.Next.Reason = ReasonResume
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
	was := r.Status
	for id, s := range r.Steps {
		e.stop(r, id, errCancelled)
		if s.Status == Pending || s.Status == Waiting {
			s.Status, s.Question = Cancelled, ""
		}
	}
	e.changed(r, was)
	return nil
}

// Delete removes a finished run's record and its worktree. Projects are kept.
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
		return fmt.Errorf("The worktree at %s still holds work. Commit or discard it first (%w)", r.Workspace.Path, err)
	}
	if err := os.RemoveAll(e.runDir(runID)); err != nil {
		return err
	}
	delete(e.runs, runID)
	e.opt.OnUpdate(Update{RunID: runID, Deleted: true})
	return nil
}

// List returns all runs, newest first.
func (e *Engine) List() []Summary {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Summary, 0, len(e.runs))
	for _, r := range e.runs {
		out = append(out, r.summary())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// Get returns a run as JSON, so that callers never share live state.
func (e *Engine) Get(id string) (json.RawMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[id]
	if !ok {
		return nil, ErrNotFound
	}
	return json.Marshal(r)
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

// eventLog appends an attempt's events to disk and sends them to listeners.
type eventLog struct {
	e       *Engine
	mu      sync.Mutex
	f       *os.File
	run     string
	step    string
	attempt int
	seq     int
}

// maxEvents stops a runaway command from filling the disk.
const maxEvents = 20000

func (e *Engine) eventPath(run, step string, attempt int) string {
	return filepath.Join(e.runDir(run), "events", fmt.Sprintf("%s.%d.jsonl", step, attempt))
}

func (e *Engine) openLog(run, step string, attempt int) (*eventLog, error) {
	f, err := os.Create(e.eventPath(run, step, attempt))
	return &eventLog{e: e, f: f, run: run, step: step, attempt: attempt}, err
}

func (l *eventLog) emit(ev harness.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil || l.seq >= maxEvents {
		return
	}
	l.seq++
	ev.Seq, ev.At = l.seq, time.Now()
	if l.seq == maxEvents {
		ev = harness.Event{Seq: l.seq, At: ev.At, Kind: harness.KindNotice, Text: "Too much output. The rest is not recorded."}
	}
	b, _ := json.Marshal(ev)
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
	f, err := os.Open(e.eventPath(run, step, attempt))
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
