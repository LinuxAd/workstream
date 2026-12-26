package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

func newRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	write(t, filepath.Join(repo, "app.txt"), "old\n")
	commitAll(t, repo, "start")
	return repo
}

func dirNames(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func wantNoWorktrees(t *testing.T, s *Server, repo string) {
	t.Helper()
	if got := dirNames(t, filepath.Join(s.Config.Home, "worktrees")); len(got) != 0 {
		t.Errorf("worktrees left behind: %v", got)
	}
	if got := gitIn(t, repo, "branch", "--format=%(refname:short)"); got != "main" {
		t.Errorf("branches = %q, want only main", got)
	}
	if got := gitIn(t, repo, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("git still records a worktree: %s", got)
	}
}

func scaffoldServer(t *testing.T) (s *Server, projects string) {
	t.Helper()
	workflows := map[string]string{}
	for _, kind := range []string{workflow.WorkspaceNew, workflow.WorkspaceRepo, workflow.WorkspaceScratch} {
		workflows[kind] = "name: W\nworkspace: " + kind + "\nscaffold: skeleton\nsteps: [{id: ok, type: handoff}]\n"
	}
	s = newServerWithWorkflows(t, workflows)
	projects = t.TempDir()
	if err := s.Config.Update(func(c *config.Config) error { c.ProjectsDir = projects; return nil }); err != nil {
		t.Fatal(err)
	}
	return s, projects
}

func addScaffold(t *testing.T, s *Server) {
	t.Helper()
	d, err := s.Library.Get("src", workflow.WorkspaceNew)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(resolveScaffold(&d), "README.md"), "hello\n")
}

func TestFailedLaunchLeavesNothingBehind(t *testing.T) {
	s, projects := scaffoldServer(t)
	h := s.Handler()
	repo := newRepo(t)
	if err := os.Mkdir(filepath.Join(projects, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	fresh := `{"source":"src","name":"new","project":"fresh"}`
	empty := `{"source":"src","name":"new","project":"empty"}`
	requests := []string{fresh, empty, `{"source":"src","name":"repo","repo":"` + repo + `"}`, `{"source":"src","name":"scratch"}`}
	for _, request := range requests {
		if w := do(h, "POST", "/api/runs", request); w.Code != 404 || !strings.Contains(w.Body.String(), "skeleton") {
			t.Fatalf("%s: %d %s", request, w.Code, w.Body)
		}
	}
	if got := dirNames(t, projects); len(got) != 1 || got[0] != "empty" {
		t.Errorf("projects = %v, want only the folder that was there", got)
	}
	if got := dirNames(t, filepath.Join(projects, "empty")); len(got) != 0 {
		t.Errorf("the folder that was there now holds %v", got)
	}
	if got := dirNames(t, filepath.Join(s.Config.Home, "runs")); len(got) != 0 {
		t.Errorf("run folders left behind: %v", got)
	}
	wantNoWorktrees(t, s, repo)

	addScaffold(t, s)
	for _, request := range requests {
		if w := do(h, "POST", "/api/runs", request); w.Code != 200 {
			t.Errorf("retry of %s: %d %s", request, w.Code, w.Body)
		}
	}
}

func TestFailedLaunchInPlaceDeletesNothing(t *testing.T) {
	s, _ := scaffoldServer(t)
	repo := newRepo(t)
	write(t, filepath.Join(repo, "mine.txt"), "uncommitted\n")
	if w := do(s.Handler(), "POST", "/api/runs", `{"source":"src","name":"repo","in_place":true,"repo":"`+repo+`"}`); w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := strings.Join(dirNames(t, repo), " "); got != ".git app.txt mine.txt" {
		t.Errorf("repo holds %s", got)
	}
}

func TestFailedChildLaunchLeavesNothingBehind(t *testing.T) {
	s, projects := scaffoldServer(t)
	repo := newRepo(t)
	parent := engine.Run{WorkflowID: "src/parent", Workflow: &workflow.Workflow{}, Workspace: workspace.Workspace{Type: workflow.WorkspaceRepo, Path: repo}}
	launch := func(kind string) error {
		_, err := s.StartChild(parent, "each", kind, "Child", nil)
		return err
	}
	kinds := []string{workflow.WorkspaceNew, workflow.WorkspaceRepo, workflow.WorkspaceScratch}
	for _, kind := range kinds {
		if err := launch(kind); err == nil || !strings.Contains(err.Error(), "skeleton") {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	if got := dirNames(t, projects); len(got) != 0 {
		t.Errorf("projects = %v", got)
	}
	if got := dirNames(t, filepath.Join(s.Config.Home, "runs")); len(got) != 0 {
		t.Errorf("run folders left behind: %v", got)
	}
	wantNoWorktrees(t, s, repo)

	addScaffold(t, s)
	for _, kind := range kinds {
		if err := launch(kind); err != nil {
			t.Errorf("retry of %s: %v", kind, err)
		}
	}
}

func TestLaunchesRefusedAtShutdownLeaveNothingBehind(t *testing.T) {
	s, projects := scaffoldServer(t)
	repo := newRepo(t)
	self := filepath.Join(projects, "workstream")
	fakeSelf(t, self)
	branches := gitIn(t, self, "branch")
	s.Engine.Close()

	contenders := []engine.AgentChoice{{Harness: "claude", Model: "a"}, {Harness: "claude", Model: "b"}}
	testAPI(t, s.Handler(), "POST", "/api/compare", map[string]any{"task": "x", "repo": repo, "contenders": contenders}, 400)
	testAPI(t, s.Handler(), "POST", "/api/improve", map[string]string{"request": "x", "harness": "claude"}, 400)
	wantNoWorktrees(t, s, repo)
	if got := gitIn(t, self, "branch"); got != branches {
		t.Errorf("branches after a refused improvement = %q, want %q", got, branches)
	}
	if got := dirNames(t, filepath.Join(s.Config.Home, "runs")); len(got) != 0 {
		t.Errorf("run folders left behind: %v", got)
	}
}
