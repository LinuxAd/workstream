package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

// setupRepo makes a repo with an ignored .env, and a committed setup script
// unless script is empty.
func setupRepo(t *testing.T, script string, mode os.FileMode) string {
	t.Helper()
	repo := t.TempDir()
	write := func(name, body string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", ".env\n", 0o644)
	write(".env", "KEY=from-the-original", 0o600)
	if script != "" {
		write(setupFile, "#!/bin/sh\n"+script, mode)
	}
	for _, args := range [][]string{
		{"init", "-q"}, {"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "x"},
	} {
		if _, err := workspace.Git(repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func startIn(t *testing.T, ws workspace.Workspace, src string, fn func(context.Context, int, harness.Request) (string, error)) (*fixture, *workflow.Workflow) {
	t.Helper()
	f := newFixture(t, fn)
	f.open()
	t.Cleanup(func() { f.e.Close() })
	w, issues := workflow.Parse([]byte("name: T\nworkspace: repo\n" + src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	f.must(f.e.Start("r", "T", "s/t", w, nil, ws))
	return f, w
}

func worktree(t *testing.T, repo string) workspace.Workspace {
	t.Helper()
	ws, err := workspace.Worktree(repo, filepath.Join(t.TempDir(), "wt"), "workstream/t")
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

const twoRoots = `steps:
  - {id: a, type: agent, prompt: first}
  - {id: b, type: agent, needs: [], prompt: second}
  - {id: c, type: agent, needs: [a, b], prompt: third}
`

func TestWorktreeSetupRunsFirst(t *testing.T) {
	ws := worktree(t, setupRepo(t, "sleep 0.2\ncp \"$WORKSPACE_REPO/.env\" .env\necho noisy-install-log\n", 0o755))
	f, w := startIn(t, ws, twoRoots, func(_ context.Context, _ int, req harness.Request) (string, error) {
		b, err := os.ReadFile(filepath.Join(req.Dir, ".env"))
		return string(b), err
	})
	r := f.wait(Succeeded)
	if r.Workflow.Steps[0].ID != setupStep || r.Steps[setupStep].Output != "noisy-install-log" {
		t.Fatalf("setup step = %+v, %+v", r.Workflow.Steps[0], r.Steps[setupStep])
	}
	if r.Steps["b"].Output != "KEY=from-the-original" {
		t.Fatalf("b saw %q", r.Steps["b"].Output)
	}
	for _, req := range f.h.requests {
		if strings.Contains(req.Prompt, "noisy-install-log") {
			t.Fatalf("setup output reached an agent: %s", req.Prompt)
		}
	}
	if len(w.Steps) != 3 || len(w.Steps[0].Needs) != 0 || len(w.Steps[1].Needs) != 0 {
		t.Fatalf("the caller's workflow changed: %+v", w.Steps)
	}
	f.wantTelemetry(map[string]uint64{"root/repo/2-3/0/0/0/branching": 1}, map[string]uint64{"outcome/root/succeeded": 1})
	// Ignored files do not count as changes or stop the worktree being removed.
	if changes, err := ws.Changes(); err != nil || len(changes) != 0 {
		t.Fatalf("changes = %+v, %v", changes, err)
	}
	f.must(f.e.Delete("r"))
}

func TestWorktreeSetupOutputSkippedBehindHandoff(t *testing.T) {
	ws := worktree(t, setupRepo(t, "echo noisy-install-log\n", 0o755))
	f, _ := startIn(t, ws, `steps:
  - {id: ok, type: handoff, message: 'Go?'}
  - {id: skipped, type: agent, when: steps.ok.output == never, prompt: no}
  - {id: a, type: agent, prompt: first}
`, echo)
	f.wait(Waiting)
	f.must(f.e.Approve("r", "ok", "yes-go", nil))
	f.wait(Succeeded)
	if p := f.h.requests[0].Prompt; strings.Contains(p, "noisy-install-log") || !strings.Contains(p, "yes-go") {
		t.Fatalf("prompt = %s", p)
	}
}

func TestWorktreeSetupFailureStopsAgents(t *testing.T) {
	for name, c := range map[string]struct {
		script string
		mode   os.FileMode
	}{
		"fails":          {"echo broken\nexit 3\n", 0o755},
		"not executable": {"echo hi\n", 0o644},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := startIn(t, worktree(t, setupRepo(t, c.script, c.mode)), twoRoots, echo)
			r := f.wait(Failed)
			if r.Steps[setupStep].Status != Failed || len(f.h.requests) != 0 {
				t.Fatalf("setup = %+v, %d agents started", r.Steps[setupStep], len(f.h.requests))
			}
			// Accepting it as it is lets the run carry on.
			f.must(f.e.Accept("r", setupStep))
			f.wait(Succeeded)
		})
	}
}

func TestNoWorktreeSetup(t *testing.T) {
	t.Setenv("WORKSPACE_REPO", "/another/runs/repo") // as when Workstream is started by a step
	inPlace, err := workspace.InPlace(setupRepo(t, "exit 1\n", 0o755))
	if err != nil {
		t.Fatal(err)
	}
	for name, ws := range map[string]workspace.Workspace{
		"in place":  inPlace,
		"no script": worktree(t, setupRepo(t, "", 0)),
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := startIn(t, ws, "steps:\n  - {id: env, type: shell, run: 'echo \"[${WORKSPACE_REPO-}]\"'}\n", echo)
			if r := f.wait(Succeeded); len(r.Steps) != 1 || r.Steps["env"].Output != "["+ws.Repo+"]" {
				t.Fatalf("steps = %+v", r.Steps["env"])
			}
		})
	}
}
