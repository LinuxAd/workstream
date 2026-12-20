package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/multi-tasker/internal/workflow"
	"github.com/LinuxAd/multi-tasker/internal/workspace"
)

func TestWatchRunSkipsOrchestratorsButNotTheirChildren(t *testing.T) {
	watched := make(chan Summary, 2)
	dir := t.TempDir()
	e, err := New(Options{
		Dir:      dir,
		OnUpdate: func(Update) {},
		Notify:   func(Summary, string) {},
		WatchRun: func(run Summary, runDir, ws string) {
			if _, err := os.Stat(filepath.Join(runDir, "run.json")); err != nil {
				t.Error(err)
			}
			watched <- run
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	wait := workflow.Step{ID: "review", Type: workflow.TypeHandoff}
	parent := &workflow.Workflow{Steps: []workflow.Step{wait, {
		ID: "fanout", Type: workflow.TypeForeach, Needs: []string{wait.ID},
	}}}
	if err := e.Start("parent", "Parent", "test/parent", parent, nil, workspace.Workspace{Path: dir}); err != nil {
		t.Fatal(err)
	}
	child := &workflow.Workflow{Steps: []workflow.Step{wait}}
	if err := e.StartChild("parent", "fanout", "child", "Child", "test/child", child, nil, workspace.Workspace{Path: dir}); err != nil {
		t.Fatal(err)
	}
	e.Close()
	close(watched)
	var ids []string
	for run := range watched {
		ids = append(ids, run.ID)
	}
	if len(ids) != 1 || ids[0] != "child" {
		t.Fatalf("watched %v, want only the child", ids)
	}
}

func TestStepWatchFollowsAttemptsAndPartialWrites(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "events"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func(data string) {
		write(filepath.Join(dir, "tmp"), data)
		if err := os.Rename(filepath.Join(dir, "tmp"), filepath.Join(dir, "run.json")); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	w := stepWatch{out: &out, dir: dir, id: "step"}
	refresh := func() {
		t.Helper()
		if err := w.refresh(); err != nil {
			t.Fatal(err)
		}
	}
	snapshot(`{"steps":{"step":{"status":"running","attempts":[{}]}}}`)
	path := eventPath(dir, "step", 0)
	first := `{"kind":"text","text":"hello\u001b"}` + "\n" + `{"kind":"session","text":"hidden"}` + "\n"
	partial := `{"kind":"text","text":"more"}`
	write(path, first+partial)
	refresh()
	if !strings.Contains(out.String(), "hello\n") || strings.Contains(out.String(), "more") || strings.Contains(out.String(), "hidden") {
		t.Fatalf("unexpected output: %q", &out)
	}
	write(path, first+partial+"\n")
	snapshot(`{"steps":{"step":{"status":"waiting","question":"Ready?","attempts":[{},{}]}}}`)
	write(eventPath(dir, "step", 1), `{"kind":"text","text":"second"}`+"\n")
	refresh()
	refresh()
	for _, text := range []string{"hello", "more", "Attempt 2", "second", "waiting: Ready?"} {
		if strings.Count(out.String(), text) != 1 {
			t.Errorf("expected %q once in %q", text, &out)
		}
	}
}
