package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/LinuxAd/multi-tasker/internal/harness"
	"github.com/LinuxAd/multi-tasker/internal/workflow"
	"github.com/LinuxAd/multi-tasker/internal/workspace"
)

func TestLaunchAgentPrecedence(t *testing.T) {
	e := &Engine{opt: Options{ResolveAgent: func(h, m string) (string, string) {
		if m == "" && h == "default" {
			m = "settings"
		}
		return h, m
	}}}
	w, issues := workflow.Parse([]byte("name: T\nsteps:\n  - {id: a, type: agent, prompt: hi, harness: pinned, model: pinned-model}\n"))
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	r := &Run{Workflow: w}
	s := &Step{}
	check := func(h, m string) {
		t.Helper()
		got := e.agentSettings(r, &w.Steps[0], s)
		if got.Harness != h || got.Model != m {
			t.Fatalf("got %s/%s, want %s/%s", got.Harness, got.Model, h, m)
		}
	}
	check("pinned", "pinned-model")
	r.LaunchAgent = &AgentChoice{Harness: "default"}
	check("default", "settings")
	r.LaunchAgent.Model = "launch"
	check("default", "launch")
	r.AgentOverride = &AgentChoice{Harness: "run", Model: "run-model"}
	check("run", "run-model")
	s.AgentOverride = &AgentChoice{Harness: "step", Model: "step-model"}
	check("step", "step-model")
}

func TestLaunchAgentNestedChildren(t *testing.T) {
	f := newFixture(t, func(_ context.Context, _ int, req harness.Request) (string, error) {
		if req.Model != "model" {
			return "", fmt.Errorf("request model = %q, want model", req.Model)
		}
		return "ok", nil
	})
	parse := func(src string) *workflow.Workflow {
		t.Helper()
		w, issues := workflow.Parse([]byte(src))
		if len(issues) != 0 {
			t.Fatal(issues)
		}
		return w
	}
	root := parse("name: Root\nsteps:\n  - {id: each, type: foreach, items: '[\"one\",\"two\"]', workflow: mid}\n")
	mid := parse("name: Mid\nsteps:\n  - {id: each, type: foreach, items: '[\"one\",\"two\"]', workflow: leaf}\n")
	leaf := parse("name: Leaf\nsteps:\n  - {id: work, type: agent, prompt: hi, harness: pinned, model: pinned-model}\n")
	var mu sync.Mutex
	var ids []string
	e, err := New(Options{Dir: f.dir, Harness: func(name string) (harness.Harness, error) {
		if name != "chosen" {
			return nil, fmt.Errorf("requested harness = %q, want chosen", name)
		}
		return f.h, nil
	}, MaxParallel: func() int { return 4 }, OnUpdate: func(Update) {}, Notify: func(Summary, string) {}, StartChild: func(parent Run, step, ref, title string, inputs map[string]string) (string, error) {
		mu.Lock()
		id := fmt.Sprintf("child-%d", len(ids))
		ids = append(ids, id)
		mu.Unlock()
		w := leaf
		if ref == "mid" {
			w = mid
		}
		return id, f.e.StartChild(parent.ID, step, id, title, "s/"+ref, w, inputs, workspace.Workspace{Path: f.ws}, parent.LaunchAgent)
	}})
	if err != nil {
		t.Fatal(err)
	}
	f.e = e
	t.Cleanup(e.Close)
	if err := e.Start("r", "Root", "s/root", root, nil, workspace.Workspace{Path: f.ws}, &AgentChoice{Harness: "chosen", Model: "model"}); err != nil {
		t.Fatal(err)
	}
	f.wait(Succeeded)
	mu.Lock()
	defer mu.Unlock()
	if len(ids) != 6 {
		t.Fatalf("children: %v", ids)
	}
	for _, id := range ids {
		b, err := e.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		var r Run
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		if r.LaunchAgent == nil || r.LaunchAgent.Harness != "chosen" || r.LaunchAgent.Model != "model" {
			t.Fatalf("%s launch: %+v", id, r.LaunchAgent)
		}
		if s := r.Steps["work"]; s != nil && (s.Attempts[0].Harness != "chosen" || s.Attempts[0].Model != "model") {
			t.Fatalf("attempt: %+v", s.Attempts[0])
		}
	}
}
