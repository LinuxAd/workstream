package engine

import (
	"errors"
	"fmt"

	"github.com/LinuxAd/workstream/internal/harness"
)

// capReached starts the error of an attempt that the run's cap kept from
// starting. No agent ran, so scores and Continue treat it differently.
const capReached = "This run has reached its spending cap"

// root is the run whose cap covers r. Caller holds e.mu.
func (e *Engine) root(r *Run) *Run {
	for e.runs[r.ParentRunID] != nil {
		r = e.runs[r.ParentRunID]
	}
	return r
}

// spend is what each run and all its descendants have cost. Caller holds e.mu.
func (e *Engine) spend() map[string]float64 {
	out := map[string]float64{}
	for _, r := range e.runs {
		cost := r.cost()
		for p := r; p != nil; p = e.runs[p.ParentRunID] {
			out[p.ID] += cost
		}
	}
	return out
}

// summary is r.summary with the cost of child runs included. Caller holds e.mu.
func (e *Engine) summary(r *Run) Summary {
	s := r.summary()
	s.CostUSD = e.spend()[r.ID]
	return s
}

// publishAncestors announces the runs whose totals include r's. Caller holds e.mu.
func (e *Engine) publishAncestors(r *Run) {
	for p := e.runs[r.ParentRunID]; p != nil; p = e.runs[p.ParentRunID] {
		sum := e.summary(p)
		e.opt.OnUpdate(Update{RunID: p.ID, Run: &sum})
	}
}

// budgetFor is the spending limit for an agent about to start: the smaller of
// the step's own and what is left under the run's cap. Spend is recorded when
// an attempt ends, so agents running side by side can overshoot the cap.
func (e *Engine) budgetFor(r *Run, step float64) (float64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.budgetLeft(r, step)
}

// budgetLeft is budgetFor for a caller that holds e.mu.
func (e *Engine) budgetLeft(r *Run, step float64) (float64, error) {
	root := e.root(r)
	if root.BudgetUSD == 0 {
		return step, nil
	}
	spent := e.spend()[root.ID]
	left := root.BudgetUSD - spent
	if left <= 0 {
		return 0, harness.BudgetError(fmt.Sprintf(capReached+" ($%.2f of $%.2f). Raise the cap, then continue.", spent, root.BudgetUSD))
	}
	if step > 0 {
		left = min(step, left)
	}
	return left, nil
}

// SetBudget changes the cap of the run's root. Nothing restarts by itself.
func (e *Engine) SetBudget(runID string, usd float64) error {
	if usd < 0 {
		return errors.New("The spending cap cannot be negative")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[runID]
	if !ok {
		return ErrNotFound
	}
	r = e.root(r)
	r.BudgetUSD = usd
	e.save(r)
	sum := e.summary(r)
	e.opt.OnUpdate(Update{RunID: r.ID, Run: &sum})
	return nil
}
