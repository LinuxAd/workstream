package server

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := workspace.Git(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeSelf makes a stand-in for Workstream's own repo, whose make targets only
// append their names to the returned log. The test target fails while there is
// a file called broken.
func fakeSelf(t *testing.T, repo string) (log string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	log = filepath.Join(t.TempDir(), "make.log")
	write(t, filepath.Join(repo, "go.mod"), "module "+modulePath+"\n\ngo 1.27\n")
	write(t, filepath.Join(repo, ".gitignore"), ".workstream/\n")
	write(t, filepath.Join(repo, "app.txt"), "old\n")
	write(t, filepath.Join(repo, "Makefile"), "test build smoke install:\n\t@echo $@ >> '"+log+"'\n\t@test $@ != test -o ! -e broken\n")
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "config", "user.name", "Test")
	gitIn(t, repo, "config", "user.email", "test@example.com")
	commitAll(t, repo, "start")
	remote := t.TempDir()
	gitIn(t, remote, "init", "--bare", "-q", "-b", "main")
	gitIn(t, repo, "remote", "add", "origin", remote)
	gitIn(t, repo, "push", "-q", "origin", "main")
	return log
}

func commitAll(t *testing.T, repo, message string) {
	t.Helper()
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", message)
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

func TestImproveLandsOnceApproved(t *testing.T) {
	h, home := newServer(t)
	projects := t.TempDir()
	repo := filepath.Join(projects, "ws")
	log := fakeSelf(t, repo)
	write(t, filepath.Join(projects, "other", "go.mod"), "module example.com/other\n")
	gitIn(t, filepath.Join(projects, "other"), "init", "-q")

	settings := telemetrySettings(t, h)
	settings.ProjectsDir = projects
	settings.DefaultHarness = "fake"
	command := []string{"sh", "-c",
		`echo "$1" > app.txt; mkdir -p .workstream; echo "feat: tweak" > .workstream/message.txt; echo done`, "fake", "{{model}}"}
	settings.Harnesses = map[string]config.Harness{"fake": {Command: command}, "pi": {Command: command}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)

	const request = "Say \"hi\"; $(touch pwned) `touch pwned`\nand more"
	started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/improve", map[string]string{"request": request}, 200))
	approvable := waitForRun(t, h, "/api/runs/"+started.ID, func(r engine.Run) bool { return r.Status != engine.Running })
	if approvable.Status != engine.Waiting {
		t.Fatalf("run %s, want it to wait for approval", approvable.Status)
	}
	if got := gitIn(t, repo, "log", "--format=%s"); got != "start" {
		t.Errorf("history of main before approval: %q", got)
	}
	run := approveImprove(t, h, started.ID)
	if run.Status != engine.Succeeded {
		t.Fatalf("run %s: %+v %+v", run.Status, run.Steps["check"], run.Steps["land"])
	}
	if run.Yolo || run.WorkflowID != improveID || run.Inputs["request"] != request || run.Workspace.Repo == "" || run.Workspace.Path != filepath.Join(home, "worktrees", started.ID) {
		t.Errorf("unexpected run: %+v", run)
	}
	if a := run.Steps["change"].Attempts[0]; a.Harness != "pi" || a.Model != "openrouter/auto-code@low" {
		t.Errorf("change agent = %s/%s, want pi/openrouter/auto-code@low", a.Harness, a.Model)
	}
	if got := gitIn(t, repo, "log", "--format=%s"); got != "feat: tweak\nstart" {
		t.Errorf("history of main: %q", got)
	}
	remote := gitIn(t, repo, "remote", "get-url", "origin")
	if got, want := gitIn(t, remote, "rev-parse", "main"), gitIn(t, repo, "rev-parse", "main"); got != want {
		t.Errorf("remote main = %s, want %s", got, want)
	}
	if got := gitIn(t, repo, "show", "--name-only", "--format=", "HEAD"); got != "app.txt" {
		t.Errorf("committed files: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "app.txt")); string(b) != "openrouter/auto-code@low\n" {
		t.Errorf("app.txt = %q, want the pinned model's name", b)
	}
	if got := readLog(t, log); got != "test build smoke install" {
		t.Errorf("make targets: %s", got)
	}
}

// approveImprove waits for the diff to be ready, approves it, and returns the
// run at its next stop.
func approveImprove(t *testing.T, h http.Handler, id string) engine.Run {
	t.Helper()
	stopped := func(r engine.Run) bool { return r.Status != engine.Running }
	waitForRun(t, h, "/api/runs/"+id, stopped)
	testAPI(t, h, "POST", "/api/runs/"+id+"/steps/approve/approve", map[string]string{}, 200)
	return waitForRun(t, h, "/api/runs/"+id, stopped)
}

// TestImproveAgent covers the choice of harness and model. Each command writes
// its own name and model, and the first check fails, so there is a retry too.
func TestImproveAgent(t *testing.T) {
	h, home := newServer(t)
	projects := t.TempDir()
	repo := filepath.Join(projects, "ws")
	fakeSelf(t, repo)
	command := func(name string) config.Harness {
		return config.Harness{Command: []string{"sh", "-c", `
			mkdir -p .workstream
			echo "feat: tweak" > .workstream/message.txt
			if test -e .workstream/tried; then rm -f broken; else touch broken .workstream/tried; fi
			echo "$1 $2" >> app.txt`, "sh", name, "{{model}}"}}
	}
	settings := telemetrySettings(t, h)
	settings.ProjectsDir = projects
	settings.DefaultHarness, settings.DefaultModel = "usual", "usual-model"
	settings.Harnesses = map[string]config.Harness{"pi": command("pi"), "usual": command("usual"), "other": command("other")}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)

	if got := decodeAPI[map[string]string](t, testAPI(t, h, "GET", "/api/improve", nil, 200)); got["harness"] != "pi" || got["model"] != "openrouter/auto-code@low" {
		t.Errorf("the page is told of the wrong default: %v", got)
	}

	const standard = "openrouter/auto-code@low"
	for _, c := range []struct{ name, harness, model, wantHarness, wantModel string }{
		{"default", "", "", "pi", standard},
		{"default named", "pi", " ", "pi", standard},
		{"model only", "", "strong", "pi", "strong"},
		{"both", " other ", " strong ", "other", "strong"},
		{"switched harness, blank model", "other", "", "other", ""},
		{"default harness of Settings, blank model", "usual", "", "usual", "usual-model"},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := map[string]string{"request": "x", "harness": c.harness, "model": c.model}
			started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/improve", in, 200))
			run := waitForRun(t, h, "/api/runs/"+started.ID, func(r engine.Run) bool { return r.Status != engine.Running })
			attempts := run.Steps["change"].Attempts
			if run.Status != engine.Waiting || len(attempts) != 2 {
				t.Fatalf("run %s after %d attempts, want it waiting after 2", run.Status, len(attempts))
			}
			for i, a := range attempts {
				if a.Harness != c.wantHarness || a.Model != c.wantModel {
					t.Errorf("attempt %d = %s/%s, want %s/%s", i+1, a.Harness, a.Model, c.wantHarness, c.wantModel)
				}
			}
		})
	}

	worktrees := func() int {
		entries, err := os.ReadDir(filepath.Join(home, "worktrees"))
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	before := worktrees()
	refuses := func(harness, model, want string) {
		t.Helper()
		in := map[string]string{"request": "x", "harness": harness, "model": model}
		if b := testAPI(t, h, "POST", "/api/improve", in, 400); !strings.Contains(string(b), want) {
			t.Errorf("got %s, want %q", b, want)
		}
	}
	refuses("missing", "", "There is no harness called")
	refuses("other", engine.LadderModel, "model ladder is empty")
	if got := worktrees(); got != before {
		t.Errorf("refused requests left %d worktrees", got-before)
	}

	settings.Ladder = []config.Rung{{Harness: "other", Model: "cheap"}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	in := map[string]string{"request": "x", "model": engine.LadderModel}
	started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/improve", in, 200))
	run := waitForRun(t, h, "/api/runs/"+started.ID, func(r engine.Run) bool { return r.Status != engine.Running })
	// The ladder itself is not wired up in this server, only accepted.
	if a := run.LaunchAgent; a == nil || a.Harness != "pi" || a.Model != engine.LadderModel {
		t.Errorf("launch agent = %+v, want the ladder", a)
	}
}

func TestImproveRefusals(t *testing.T) {
	h, _ := newServer(t)
	projects := t.TempDir()
	settings := telemetrySettings(t, h)
	settings.ProjectsDir = projects
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	refuses := func(request, want string) {
		t.Helper()
		if b := testAPI(t, h, "POST", "/api/improve", map[string]string{"request": request}, 400); !strings.Contains(string(b), want) {
			t.Errorf("got %s, want %q", b, want)
		}
	}
	refuses(" \n", "Describe what should change")
	refuses("x", "was not found")

	repo := filepath.Join(projects, "ws")
	fakeSelf(t, repo)
	if b := testAPI(t, h, "GET", "/api/improve", nil, 200); !strings.Contains(string(b), `"repo":`) {
		t.Errorf("the repo was not found: %s", b)
	}
	gitIn(t, repo, "switch", "-q", "-c", "topic")
	refuses("x", "is not on main")
	if b := testAPI(t, h, "GET", "/api/improve", nil, 200); !strings.Contains(string(b), "is not on main") {
		t.Errorf("the page is not told: %s", b)
	}
	if b := testAPI(t, h, "GET", "/api/runs", nil, 200); strings.TrimSpace(string(b)) != "[]" {
		t.Errorf("a refused request left a run: %s", b)
	}
}

func TestImproveSendsConflictsBack(t *testing.T) {
	h, _ := newServer(t)
	projects := t.TempDir()
	repo := filepath.Join(projects, "ws")
	log := fakeSelf(t, repo)

	settings := telemetrySettings(t, h)
	settings.ProjectsDir = projects
	// The first call changes a line that main then changes too. The second resolves the conflict.
	settings.Harnesses = map[string]config.Harness{"pi": {Command: []string{"sh", "-c", `
		if test -e .workstream/message.txt; then
			git rebase main
			echo both > app.txt
			git add app.txt
			GIT_EDITOR=true git rebase --continue
		else
			mkdir -p .workstream
			echo "feat: tweak" > .workstream/message.txt
			echo ours > app.txt
			cd "$1" && echo theirs > app.txt && git commit -qam other && git push -q origin main
		fi
		echo done`, "pi", repo}}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)

	started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/improve", map[string]string{"request": "x"}, 200))
	approveImprove(t, h, started.ID) // sent back by the conflict, so the new diff needs approval too
	run := approveImprove(t, h, started.ID)
	if run.Status != engine.Succeeded || len(run.Steps["change"].Attempts) != 2 {
		t.Fatalf("run %s: %+v %+v", run.Status, run.Steps["rebase"], run.Steps["land"])
	}
	remote := gitIn(t, repo, "remote", "get-url", "origin")
	if got := gitIn(t, remote, "log", "--format=%s", "main"); got != "feat: tweak\nother\nstart" {
		t.Errorf("history of the remote main: %q", got)
	}
	if got := gitIn(t, remote, "show", "main:app.txt"); got != "both" {
		t.Errorf("app.txt = %q", got)
	}
	if got := readLog(t, log); got != "test build smoke test build smoke test build smoke install" {
		t.Errorf("make targets: %s", got)
	}
}

// TestLand runs the real scripts of the rebase and land steps.
func TestLand(t *testing.T) {
	w, issues := workflow.Parse(improveYAML)
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	if w.Step("land").OnFail != nil {
		t.Error("a failure to land, push or install must not be sent to an agent")
	}

	type fixture struct{ repo, tree, log string }
	setup := func(t *testing.T) fixture {
		dir := t.TempDir()
		f := fixture{repo: filepath.Join(dir, "repo"), tree: filepath.Join(dir, "tree")}
		f.log = fakeSelf(t, f.repo)
		if _, err := workspace.Worktree(f.repo, f.tree, "run"); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(f.tree, ".workstream", "message.txt"), "feat: tweak\n\nCo-Authored-By: Someone <a@example.com>\n")
		return f
	}
	land := func(t *testing.T, f fixture, wantErr string) {
		t.Helper()
		var out []byte
		var err error
		for _, step := range []string{"rebase", "land"} {
			cmd := exec.Command("bash", "-c", w.Step(step).Run)
			cmd.Dir = f.tree
			var b []byte
			b, err = cmd.CombinedOutput()
			out = append(out, b...)
			if err != nil {
				break
			}
		}
		if (err != nil) != (wantErr != "") || !strings.Contains(string(out), wantErr) {
			t.Fatalf("err %v, want %q, output:\n%s", err, wantErr, out)
		}
	}
	history := func(t *testing.T, f fixture, want string) {
		t.Helper()
		if got := strings.ReplaceAll(gitIn(t, f.repo, "log", "--format=%s", "main"), "\n", ", "); got != want {
			t.Errorf("history of main: %q, want %q", got, want)
		}
	}
	targets := func(t *testing.T, f fixture, want string) {
		t.Helper()
		if got := readLog(t, f.log); got != want {
			t.Errorf("make targets: %q, want %q", got, want)
		}
	}

	t.Run("one commit without attribution, even if the agent committed", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		commitAll(t, f.tree, "by the agent")
		write(t, filepath.Join(f.tree, "more.txt"), "more\n")
		land(t, f, "")
		history(t, f, "feat: tweak, start")
		targets(t, f, "install")
		if body := gitIn(t, f.repo, "log", "-1", "--format=%B"); strings.Contains(body, "Co-Authored-By") {
			t.Errorf("attribution kept: %s", body)
		}
	})

	t.Run("nothing changed", func(t *testing.T) {
		f := setup(t)
		land(t, f, "Nothing was changed")
		targets(t, f, "")
	})

	t.Run("nothing changed but main moved on", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.repo, "other.txt"), "other\n")
		commitAll(t, f.repo, "other")
		land(t, f, "Nothing was changed")
	})

	t.Run("checkout not on main", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		gitIn(t, f.repo, "switch", "-q", "-c", "topic")
		land(t, f, "is not on main")
		history(t, f, "start")
	})

	t.Run("rerun after overlapping edits in the checkout", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		write(t, filepath.Join(f.repo, "app.txt"), "the owner's edit\n")
		land(t, f, "main could not take the change")
		history(t, f, "start")
		if b, _ := os.ReadFile(filepath.Join(f.repo, "app.txt")); string(b) != "the owner's edit\n" {
			t.Errorf("the owner's edit was lost: %q", b)
		}
		gitIn(t, f.repo, "checkout", "-q", "--", "app.txt")
		land(t, f, "")
		history(t, f, "feat: tweak, start")
	})

	t.Run("rerun after pushing only installs", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		land(t, f, "")
		gitIn(t, f.repo, "remote", "remove", "origin")
		land(t, f, "")
		history(t, f, "feat: tweak, start")
		targets(t, f, "install install")
	})

	t.Run("a rejected push can be retried without landing again", func(t *testing.T) {
		f := setup(t)
		remote := gitIn(t, f.repo, "remote", "get-url", "origin")
		hook := filepath.Join(remote, "hooks", "pre-receive")
		write(t, hook, "#!/bin/sh\nexit 1\n")
		if err := os.Chmod(hook, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		land(t, f, "landed on local main but could not be pushed")
		history(t, f, "feat: tweak, start")
		targets(t, f, "")
		if err := os.Remove(hook); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(f.repo, "other.txt"), "other\n")
		commitAll(t, f.repo, "other")
		land(t, f, "")
		if got := gitIn(t, remote, "log", "--format=%s", "main"); got != "feat: tweak\nstart" {
			t.Errorf("remote history: %q", got)
		}
		history(t, f, "other, feat: tweak, start")
		targets(t, f, "install")
	})

	t.Run("unrelated local commits are not published", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.repo, "other.txt"), "other\n")
		commitAll(t, f.repo, "other")
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		land(t, f, "not directly based on origin/main")
		history(t, f, "other, start")
		remote := gitIn(t, f.repo, "remote", "get-url", "origin")
		if got := gitIn(t, remote, "log", "--format=%s", "main"); got != "start" {
			t.Errorf("remote history: %q", got)
		}
		targets(t, f, "test build smoke")
	})

	t.Run("main moved on, and a failed recheck is not skipped", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		write(t, filepath.Join(f.repo, "broken"), "")
		commitAll(t, f.repo, "other")
		land(t, f, "Rebasing")
		land(t, f, "[test] Error")
		history(t, f, "other, start")
		targets(t, f, "test test")
		gitIn(t, f.repo, "rm", "-q", "broken")
		commitAll(t, f.repo, "fixed")
		gitIn(t, f.repo, "push", "-q", "origin", "main")
		land(t, f, "")
		history(t, f, "feat: tweak, fixed, other, start")
		targets(t, f, "test test test build smoke install")
	})

	t.Run("conflict", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		write(t, filepath.Join(f.repo, "app.txt"), "different\n")
		commitAll(t, f.repo, "other")
		land(t, f, "CONFLICT")
		land(t, f, "could not be rebased onto newer work")
		history(t, f, "other, start")
		if got := gitIn(t, f.tree, "log", "--format=%s", "run"); got != "feat: tweak\nstart" {
			t.Errorf("the run's branch: %q", got)
		}
		if got := gitIn(t, f.tree, "status", "--porcelain", "--branch"); got != "## run" {
			t.Errorf("the rebase was not undone: %q", got)
		}
	})

	t.Run("an unfinished rebase is not committed", func(t *testing.T) {
		f := setup(t)
		write(t, filepath.Join(f.tree, "app.txt"), "new\n")
		commitAll(t, f.tree, "by the agent")
		write(t, filepath.Join(f.repo, "app.txt"), "different\n")
		commitAll(t, f.repo, "other")
		if _, err := workspace.Git(f.tree, "rebase", "main"); err == nil {
			t.Fatal("expected a conflict")
		}
		land(t, f, "still in progress")
		history(t, f, "other, start")
	})
}
