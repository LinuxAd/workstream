package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

// TestPushRecoversFromConflict runs the real add-feature workflow while someone
// else pushes an overlapping change. The starter workflows live in another repo,
// so WORKSTREAM_WORKFLOWS must name a checkout of it.
func TestPushRecoversFromConflict(t *testing.T) {
	library := os.Getenv("WORKSTREAM_WORKFLOWS")
	if library == "" {
		t.Skip("WORKSTREAM_WORKFLOWS does not name a checkout of workstream-workflows")
	}
	src, err := os.ReadFile(filepath.Join(library, "workflows", "add-feature.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	w, issues := workflow.Parse(src)
	if len(issues) > 0 {
		t.Fatal(issues)
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_EDITOR", "true")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := workspace.Git(dir, args...)
		if err != nil {
			t.Error(err)
		}
		return out
	}
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Error(err)
		}
	}
	identify := func(dir string) {
		git(dir, "config", "user.name", "Test")
		git(dir, "config", "user.email", "test@example.com")
	}

	remote, other := t.TempDir(), t.TempDir()
	const both = "start\ntheirs\nours\n"
	f := newFixture(t, func(_ context.Context, n int, req harness.Request) (string, error) {
		switch n {
		case 1: // plan
			if err := os.MkdirAll(filepath.Join(req.Dir, ".workstream"), 0o755); err != nil {
				return "", err
			}
			write(req.Dir, ".workstream/plan.md", "plan\n")
			write(req.Dir, ".workstream/check.sh", "! grep -E '^(<<<<<<<|>>>>>>>)' app.txt\n")
		case 2: // build
			write(req.Dir, "app.txt", "start\nours\n")
		case 3: // review
		case 4: // commit, just after main moved on
			git(req.Dir, "commit", "-qam", "ours")
			write(other, "app.txt", "start\ntheirs\n")
			git(other, "commit", "-qam", "theirs")
			git(other, "push", "-q", "origin", "main")
		default: // asked for help: finish the rebase, whether or not one was left open
			if _, err := workspace.Git(req.Dir, "rev-parse", "--verify", "-q", "REBASE_HEAD"); err != nil {
				git(req.Dir, "fetch", "-q", "origin", "main")
				if _, err := workspace.Git(req.Dir, "rebase", "FETCH_HEAD"); err == nil {
					break
				}
			}
			write(req.Dir, "app.txt", both)
			git(req.Dir, "add", "app.txt")
			git(req.Dir, "rebase", "--continue")
		}
		return "Done.\nVERDICT: PASS", nil
	})

	git(remote, "init", "-q", "--bare", "-b", "main")
	git(f.ws, "init", "-q", "-b", "main")
	identify(f.ws)
	write(f.ws, ".gitignore", ".workstream/\n")
	write(f.ws, "app.txt", "start\n")
	git(f.ws, "add", "-A")
	git(f.ws, "commit", "-qm", "start")
	git(f.ws, "remote", "add", "origin", remote)
	git(f.ws, "push", "-q", "origin", "main")
	git(other, "clone", "-q", remote, ".")
	identify(other)
	git(f.ws, "switch", "-q", "-c", "run")
	if t.Failed() {
		t.FailNow()
	}

	f.open()
	t.Cleanup(func() { f.e.Close() })
	if err := f.e.Start("r", "T", "s/add-feature", w, map[string]string{"feature": "x", "check": ""}, workspace.Workspace{Path: f.ws}); err != nil {
		t.Fatal(err)
	}
	// A fix may send the work back past a handoff, so approve each time.
	r := f.run()
	for end := time.Now().Add(30 * time.Second); r.Status == Running || r.Status == Waiting; r = f.run() {
		if time.Now().After(end) {
			t.Fatalf("run is still %s", r.Status)
		}
		for id, fields := range map[string]map[string]string{"approve-plan": nil, "approve": {"deliver": "push to main"}} {
			if r.Steps[id].Status == Waiting {
				f.must(f.e.Approve("r", id, "", fields))
			}
		}
		time.Sleep(5 * time.Millisecond)
	}

	if w.Step("push").Type != workflow.TypeShell {
		t.Error("the push step is no longer a command")
	}
	for id, s := range r.Steps {
		if s.Status == Failed && id != "push" {
			t.Fatalf("the run failed too early, at %s: %s\n%s", id, s.Error, s.Output)
		}
	}
	if r.Status != Succeeded {
		t.Fatalf("an overlapping change on main left the run %s: %s\n%s", r.Status, r.Steps["push"].Error, r.Steps["push"].Output)
	}
	if got := git(remote, "show", "main:app.txt"); got+"\n" != both {
		t.Errorf("app.txt on main = %q, want %q", got, both)
	}
	if got := git(remote, "log", "--format=%s", "main"); got != "ours\ntheirs\nstart" {
		t.Errorf("history of main = %q", got)
	}
}
