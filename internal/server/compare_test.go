package server

import (
	"os"
	"path/filepath"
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
