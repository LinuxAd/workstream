package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

const handoffChild = `
name: Child
inputs: [{id: task, default: x}]
steps:
  - {id: ok, type: handoff}
`

const agentChild = `
name: Child
inputs: [{id: task, default: x}]
steps:
  - {id: work, type: agent, prompt: go}
`

func eachStep(parallel bool) string {
	return fmt.Sprintf(`
steps:
  - {id: each, type: foreach, items: "{{inputs.items}}", workflow: child, parallel: %t, with: {task: "{{item}}"}}
`, parallel)
}

// checkedEach fails its check once the file "go" appears, which reopens step a
// and so resets the for-each while its children are active.
func checkedEach(parallel bool) string {
	return fmt.Sprintf(`
steps:
  - {id: a, type: agent, prompt: go}
  - {id: each, type: foreach, needs: [a], items: '["one","two"]', workflow: child, parallel: %t, with: {task: "{{item}}"}}
  - id: check
    type: shell
    needs: [a]
    run: "test -f fixed && exit 0; while ! test -f go; do sleep 0.01; done; touch fixed; exit 1"
    on_fail: {retry: a, max: 1}
`, parallel)
}

func (f *fixture) eventually(what string, ok func() bool) {
	f.t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	b, _ := json.MarshalIndent(f.run().Steps, "", " ")
	f.t.Fatalf("never happened: %s: %s", what, b)
}

// status is empty for a run that does not exist.
func (f *fixture) status(id string) Status {
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	if r := f.e.runs[id]; r != nil {
		return r.Status
	}
	return ""
}

func (f *fixture) waitStatus(id string, want Status) {
	f.t.Helper()
	f.eventually(id+" is "+string(want), func() bool { return f.status(id) == want })
}

// waitRecorded waits for the parent to have recorded child i as waiting, and
// returns its run id.
func (f *fixture) waitRecorded(i int) string {
	f.t.Helper()
	var id string
	f.eventually(fmt.Sprintf("child %d is recorded as waiting", i), func() bool {
		if cs := f.run().Steps["each"].Children; len(cs) > i && cs[i].Status == Waiting {
			id = cs[i].RunID
		}
		return id != ""
	})
	return id
}

func bothModes(t *testing.T, fn func(t *testing.T, parallel bool)) {
	t.Run("sequential", func(t *testing.T) { fn(t, false) })
	t.Run("parallel", func(t *testing.T) { fn(t, true) })
}

func TestForeachResetWhileChildrenAreActive(t *testing.T) {
	bothModes(t, func(t *testing.T, parallel bool) {
		f, _ := startWithChildren(t, checkedEach(parallel), handoffChild, echo)
		old := []string{f.waitRecorded(0)}
		if parallel {
			old = append(old, f.waitRecorded(1))
		}
		f.must(os.WriteFile(filepath.Join(f.ws, "go"), nil, 0o600))
		for _, id := range old {
			f.waitStatus(id, Cancelled)
		}
		f.eventually("the for-each starts again", func() bool { return len(f.run().Steps["each"].Attempts) == 2 })
		for i := range 2 {
			f.must(f.e.Approve(f.waitRecorded(i), "ok", "", nil))
		}
		for i, c := range f.wait(Succeeded).Steps["each"].Children {
			if c.Status != Succeeded || c.RunID == old[0] {
				t.Errorf("child %d = %+v", i, c)
			}
		}
	})
}

func TestForeachChildStartedDuringResetIsCancelled(t *testing.T) {
	bothModes(t, func(t *testing.T, parallel bool) {
		reached, release := make(chan struct{}), make(chan struct{})
		f, _ := startWithChildren(t, checkedEach(parallel), handoffChild, echo, func(n int) {
			if n == 1 {
				close(reached)
				<-release
			}
		})
		<-reached
		f.must(os.WriteFile(filepath.Join(f.ws, "go"), nil, 0o600))
		f.eventually("the for-each starts again", func() bool { return len(f.run().Steps["each"].Attempts) == 2 })
		newer := f.waitRecorded(0)
		close(release)
		f.waitStatus("child-each-1", Cancelled)
		if c := f.run().Steps["each"].Children[0]; c.RunID != newer || c.Status != Waiting {
			t.Errorf("the newer attempt's child was overwritten: %+v", c)
		}
		for i := range 2 {
			f.must(f.e.Approve(f.waitRecorded(i), "ok", "", nil))
		}
		f.wait(Succeeded)
	})
}

func TestForeachReattachesAfterRestart(t *testing.T) {
	bothModes(t, func(t *testing.T, parallel bool) {
		f, started := startWithChildren(t, eachStep(parallel), handoffChild, echo)
		first := f.waitRecorded(0)
		f.must(f.e.Approve(first, "ok", "", nil))
		f.waitStatus(first, Succeeded)
		second := f.waitRecorded(1)
		if parallel {
			f.waitRecorded(2)
		}
		f.e.Close()
		f.reopen()
		if got := f.status(second); got != Waiting {
			t.Fatalf("the waiting child is %s after a restart", got)
		}
		cs := f.wait(Failed).Steps["each"].Children
		if len(cs) != 3 || cs[0].RunID != first || cs[1].RunID != second || cs[1].Status != Waiting {
			t.Fatalf("children after a restart = %+v", cs)
		}
		f.must(f.e.Rerun("r", "each", true, ""))
		f.must(f.e.Approve(second, "ok", "", nil))
		f.must(f.e.Approve(f.waitRecorded(2), "ok", "", nil))
		cs = f.wait(Succeeded).Steps["each"].Children
		if len(*started) != 3 || cs[0].RunID != first || cs[1].RunID != second {
			t.Errorf("started %v, children = %+v", *started, cs)
		}
		for _, c := range cs {
			if c.Status != Succeeded {
				t.Errorf("child = %+v", c)
			}
		}
	})
}

func TestForeachResumeReplacesLostChildren(t *testing.T) {
	f, started := startWithChildren(t, eachStep(true), handoffChild, echo)
	kept, cancelled, deleted := f.waitRecorded(0), f.waitRecorded(1), f.waitRecorded(2)
	f.e.Close()
	f.reopen()
	f.must(f.e.Cancel(cancelled))
	f.must(f.e.Cancel(deleted))
	f.must(f.e.Delete(deleted))
	f.must(f.e.Rerun("r", "each", true, ""))
	for i, old := range []string{"", cancelled, deleted} {
		id := f.waitRecorded(i)
		if i == 0 && id != kept || id == old {
			t.Errorf("child %d = %s", i, id)
		}
		f.must(f.e.Approve(id, "ok", "", nil))
	}
	f.wait(Succeeded)
	if len(*started) != 5 {
		t.Errorf("started = %v", *started)
	}
}

func TestForeachFreshRerunAfterRestartStartsEverythingAgain(t *testing.T) {
	f, started := startWithChildren(t, eachStep(true), handoffChild, echo)
	old := []string{f.waitRecorded(0), f.waitRecorded(1), f.waitRecorded(2)}
	f.e.Close()
	f.reopen()
	f.must(f.e.Rerun("r", "each", false, ""))
	for i, id := range old {
		f.waitStatus(id, Cancelled)
		if now := f.waitRecorded(i); now == id {
			t.Errorf("child %d was kept", i)
		}
	}
	if len(*started) != 6 {
		t.Errorf("started = %v", *started)
	}
}

func TestForeachResumeDoesNotReattachAChangedItem(t *testing.T) {
	f, started := startWithChildren(t, eachStep(true), handoffChild, echo)
	old := []string{f.waitRecorded(0), f.waitRecorded(1), f.waitRecorded(2)}
	f.e.Close()
	path := filepath.Join(f.dir, "r", "run.json")
	b, err := os.ReadFile(path)
	f.must(err)
	f.must(os.WriteFile(path, []byte(strings.Replace(string(b), `- alpha\n- beta`, `- alpha\n- delta`, 1)), 0o600))
	f.reopen()
	f.must(f.e.Rerun("r", "each", true, ""))
	f.waitStatus(old[1], Cancelled)
	if f.waitRecorded(0) != old[0] || f.waitRecorded(1) == old[1] || f.waitRecorded(2) != old[2] {
		t.Errorf("children = %+v", f.run().Steps["each"].Children)
	}
	if len(*started) != 4 || (*started)[3] != "|delta" {
		t.Errorf("started = %q", *started)
	}
}

// A child that was itself interrupted is replaced, so what it had started must
// not be left waiting for a person.
func TestForeachResumeReplacesAnInterruptedChildAndItsDescendants(t *testing.T) {
	f, started := startWithChildren(t, `
steps:
  - {id: each, type: foreach, items: '["one"]', workflow: child}
`, agentChild, block)
	f.eventually("the child's agent starts", func() bool {
		f.h.mu.Lock()
		defer f.h.mu.Unlock()
		return len(f.h.requests) == 1
	})
	w, issues := workflow.Parse([]byte(handoffChild))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(f.e.StartChild("child-each-1", "work", "grandchild", "G", "s/g", w, nil, workspace.Workspace{Path: t.TempDir()}))
	f.e.Close()
	f.reopen()
	if a, b := f.status("child-each-1"), f.status("grandchild"); a != Failed || b != Waiting {
		t.Fatalf("after a restart the child is %s and the grandchild %s", a, b)
	}
	f.must(f.e.Rerun("r", "each", true, ""))
	f.wait(Succeeded)
	f.waitStatus("grandchild", Cancelled)
	if len(*started) != 2 {
		t.Errorf("started = %v", *started)
	}
}

// No step of a run created during shutdown ever starts, so it must not be
// recorded as finished work that a resume would then keep.
func TestForeachChildStartedDuringShutdownRunsAfterResume(t *testing.T) {
	reached, release := make(chan struct{}), make(chan struct{})
	f, started := startWithChildren(t, `
steps:
  - {id: each, type: foreach, items: '["one"]', workflow: child}
`, handoffChild, echo, func(n int) {
		if n == 1 {
			close(reached)
			<-release
		}
	})
	<-reached
	done := make(chan struct{})
	go func() { f.e.Close(); close(done) }()
	f.eventually("the engine is closing", func() bool { f.e.mu.Lock(); defer f.e.mu.Unlock(); return f.e.closed })
	close(release)
	<-done
	f.reopen()
	f.must(f.e.Rerun("r", "each", true, ""))
	f.must(f.e.Approve(f.waitRecorded(0), "ok", "", nil))
	f.wait(Succeeded)
	if len(*started) != 2 {
		t.Errorf("started = %v", *started)
	}
}

func TestLadderClimbKeepsTheWholeStartPrompt(t *testing.T) {
	rules := filepath.Join(t.TempDir(), "rules.md")
	if err := os.WriteFile(rules, []byte("FIRST RULE\n"+strings.Repeat("filler\n", 5000)), 0o600); err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf("context: [%q]\nsteps:\n  - id: work\n    type: agent\n    prompt: |\n      FIRST TASK LINE\n%s", rules, strings.Repeat("      detail\n", 4000))
	f := startLadder(t, rungs("weak", "strong"), src, weakFails)
	f.wait(Succeeded)
	for _, want := range []string{"FIRST RULE", "FIRST TASK LINE"} {
		if !strings.Contains(f.h.requests[1].Prompt, want) {
			t.Errorf("the next rung's prompt lacks %q", want)
		}
	}
}

// After a restart no job is left to cancel the children when the for-each is
// reset, and it may be a long time before it runs again.
func TestForeachResetAfterRestartCancelsChildren(t *testing.T) {
	f, _ := startWithChildren(t, `
steps:
  - {id: first, type: handoff}
  - {id: each, type: foreach, items: '["one"]', workflow: child}
`, handoffChild, echo)
	f.must(f.e.Approve("r", "first", "", nil))
	child := f.waitRecorded(0)
	f.e.Close()
	f.reopen()
	f.must(f.e.Rerun("r", "first", false, ""))
	if got := f.status(child); got != Cancelled {
		t.Errorf("the child is %s", got)
	}
}
