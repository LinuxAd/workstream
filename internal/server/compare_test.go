package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
)

type comparisonReply struct {
	Task, Check, Repo string
	Contenders        []contender
}

func TestCompare(t *testing.T) {
	h, home := newServer(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "config", "user.name", "Test")
	gitIn(t, repo, "config", "user.email", "test@example.com")
	write(t, filepath.Join(repo, "app.txt"), "old\n")
	commitAll(t, repo, "start")

	settings := telemetrySettings(t, h)
	// The fake agent writes its model to the file, so only "good" passes the check.
	command := []string{"sh", "-c", `echo "$1" > app.txt; echo done`, "fake", "{{model}}"}
	settings.Harnesses = map[string]config.Harness{"fake": {Command: command}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)

	good, bad := engine.AgentChoice{Harness: "fake", Model: "good"}, engine.AgentChoice{Harness: "fake", Model: "bad"}
	request := map[string]any{"task": "Change it", "repo": repo, "check": "grep -q good app.txt", "budget_usd": 2}
	for _, contenders := range [][]engine.AgentChoice{
		{good},
		{good, good},
		{good, {Harness: "nope"}},
		{good, {Harness: "fake", Model: engine.LadderModel}}, // empty ladder
		{good, bad, good, bad, good, bad, good},
	} {
		request["contenders"] = contenders
		testAPI(t, h, "POST", "/api/compare", request, 400)
	}
	if dirs, _ := os.ReadDir(filepath.Join(home, "worktrees")); len(dirs) != 0 {
		t.Fatalf("a refused comparison left worktrees: %v", dirs)
	}

	request["contenders"] = []engine.AgentChoice{good, bad}
	group := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/compare", request, 200)).ID
	var got comparisonReply
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got = decodeAPI[comparisonReply](t, testAPI(t, h, "GET", "/api/compare/"+group, nil, 200))
		if len(got.Contenders) == 2 && got.Contenders[0].Passed != nil && got.Contenders[1].Passed != nil {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("comparison did not finish: %+v", got)
		}
	}
	a, b := got.Contenders[0], got.Contenders[1]
	if a.Model != "good" || !*a.Passed || a.Status != engine.Succeeded || a.Files == nil || *a.Files != 1 || a.Added != 1 || a.Deleted != 1 {
		t.Fatalf("good = %+v", a)
	}
	if b.Model != "bad" || *b.Passed || b.Status != engine.Failed || b.Error == "" {
		t.Fatalf("bad = %+v", b)
	}
	run := waitForRun(t, h, "/api/runs/"+a.Run, func(engine.Run) bool { return true })
	if run.WorkflowID != compareID || run.Group != group || run.BudgetUSD != 2 {
		t.Fatalf("run = %+v", run)
	}

	winner := "/api/compare/" + group + "/winner"
	testAPI(t, h, "POST", winner, map[string]string{"run": "elsewhere"}, 400)
	testAPI(t, h, "POST", "/api/compare/nope/winner", map[string]string{"run": a.Run}, 404)
	testAPI(t, h, "POST", winner, map[string]string{"run": b.Run}, 200)
	testAPI(t, h, "POST", winner, map[string]string{"run": a.Run}, 200)
	list := decodeAPI[[]comparisonSummary](t, testAPI(t, h, "GET", "/api/compare", nil, 200))
	if len(list) != 1 || list[0].ID != group || list[0].Task != "Change it" || list[0].Winner != "good" {
		t.Fatalf("list = %+v", list)
	}
	got = decodeAPI[comparisonReply](t, testAPI(t, h, "GET", "/api/compare/"+group, nil, 200))
	if !got.Contenders[0].Winner || got.Contenders[1].Winner {
		t.Fatalf("winners = %+v", got.Contenders)
	}
	testAPI(t, h, "POST", winner, map[string]string{"run": ""}, 200)
	if list = decodeAPI[[]comparisonSummary](t, testAPI(t, h, "GET", "/api/compare", nil, 200)); list[0].Winner != "" {
		t.Fatalf("cleared = %+v", list)
	}

	// Keep the passing contender as a new commit on main.
	waitForRun(t, h, "/api/runs/"+b.Run, func(engine.Run) bool { return true })
	keep := "/api/compare/" + group + "/keep"
	testAPI(t, h, "POST", "/api/compare/nope/keep", map[string]string{"run": a.Run}, 404)
	testAPI(t, h, "POST", keep, map[string]string{"run": "elsewhere"}, 400)

	// Refuse while the repo has uncommitted changes.
	write(t, filepath.Join(repo, "app.txt"), "dirty\n")
	testAPI(t, h, "POST", keep, map[string]string{"run": a.Run}, 400)
	gitIn(t, repo, "checkout", "--", "app.txt")

	kept := decodeAPI[struct {
		Commit string
		Branch string
	}](t, testAPI(t, h, "POST", keep, map[string]string{"run": a.Run}, 200))
	if kept.Commit == "" || kept.Branch != "main" {
		t.Fatalf("kept = %+v", kept)
	}
	if head := gitIn(t, repo, "rev-parse", "HEAD"); head != kept.Commit {
		t.Fatalf("HEAD = %q, want %q", head, kept.Commit)
	}
	if msg := gitIn(t, repo, "log", "-1", "--format=%B"); msg != "Change it" {
		t.Fatalf("commit message = %q, want %q", msg, "Change it")
	}
	if raw, err := os.ReadFile(filepath.Join(repo, "app.txt")); err != nil || string(raw) != "good\n" {
		t.Fatalf("app.txt = %q, err = %v", raw, err)
	}
	got = decodeAPI[comparisonReply](t, testAPI(t, h, "GET", "/api/compare/"+group, nil, 200))
	if got.Contenders[0].KeptCommit != kept.Commit || got.Contenders[1].KeptCommit != "" {
		t.Fatalf("kept_commit = %+v", got.Contenders)
	}

	// Refuse keeping the same run again.
	testAPI(t, h, "POST", keep, map[string]string{"run": a.Run}, 400)

	// Refuse a second run whose patch conflicts, leaving the repo clean.
	testAPI(t, h, "POST", keep, map[string]string{"run": b.Run}, 400)
	if status := gitIn(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("repo left dirty after conflict: %q", status)
	}
	if head := gitIn(t, repo, "rev-parse", "HEAD"); head != kept.Commit {
		t.Fatalf("HEAD moved after conflict: %q", head)
	}
}

func TestKeepUndoesARefusedCommit(t *testing.T) {
	h, _ := newServer(t)
	repo := newRepo(t)
	const odd = ":(glob)* é\n\"x\""
	for _, name := range []string{"gone.txt", "other.txt", "swap", "pack/x", odd} {
		write(t, filepath.Join(repo, name), "old\n")
	}
	write(t, filepath.Join(repo, ".gitignore"), "*.log\n")
	commitAll(t, repo, "more")
	if err := os.Mkdir(filepath.Join(repo, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "build.log"), "ignored\n")

	settings := telemetrySettings(t, h)
	script := `set -e
echo changed > app.txt; echo changed > "$1"; rm gone.txt
rm swap; mkdir swap; echo changed > swap/x
rm -r pack; echo changed > pack
mkdir -p empty made/deep; echo changed > empty/a; echo changed > made/deep/b; echo changed > made/c; echo changed > "*"; echo changed > -dash
echo done`
	settings.Harnesses = map[string]config.Harness{"fake": {Command: []string{"sh", "-c", script, "fake", odd, "{{model}}"}}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	contenders := []engine.AgentChoice{{Harness: "fake", Model: "a"}, {Harness: "fake", Model: "b"}}
	group := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/compare", map[string]any{"task": "x", "repo": repo, "contenders": contenders}, 200)).ID
	id := decodeAPI[comparisonReply](t, testAPI(t, h, "GET", "/api/compare/"+group, nil, 200)).Contenders[0].Run
	waitForRun(t, h, "/api/runs/"+id, finished)

	hook := filepath.Join(repo, ".git", "hooks", "pre-commit")
	write(t, hook, `#!/bin/sh
for f in app.txt swap/x made/c pack empty/a; do echo formatted >> $f; done
git add app.txt made/c
git rm -q --cached empty/a -f
if [ -e .git/meddle ]; then echo changed > other.txt; echo log > "hook output"; fi
echo hook says no
exit 1
`)
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := func() string {
		return decodeAPI[struct{ Error string }](t, testAPI(t, h, "POST", "/api/compare/"+group+"/keep", map[string]string{"run": id}, 400)).Error
	}
	head := gitIn(t, repo, "rev-parse", "HEAD")
	files := dirNames(t, repo)

	if got := keep(); got != "git commit: hook says no" {
		t.Errorf("error = %q", got)
	}
	if got := gitIn(t, repo, "status", "--porcelain", "--untracked-files=all"); got != "" {
		t.Fatalf("checkout left modified:\n%s", got)
	}
	if got := dirNames(t, repo); !slices.Equal(got, files) {
		t.Errorf("repo holds %q, want %q", got, files)
	}

	write(t, filepath.Join(repo, ".git", "meddle"), "")
	got := keep()
	if !strings.Contains(got, "hook says no") || !strings.Contains(got, `"hook output", "other.txt"`) || strings.Contains(got, "app.txt") {
		t.Errorf("error = %q", got)
	}
	if got := gitIn(t, repo, "status", "--porcelain", "--untracked-files=all"); got != " M other.txt\n?? \"hook output\"" {
		t.Errorf("status = %q, want only the hook's own changes", got)
	}
	if got := gitIn(t, repo, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved to %s", got)
	}

	gitIn(t, repo, "checkout", "--", "other.txt")
	for _, path := range []string{hook, filepath.Join(repo, "hook output")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	testAPI(t, h, "POST", "/api/compare/"+group+"/keep", map[string]string{"run": id}, 200)
}
