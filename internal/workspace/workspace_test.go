package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func repo(t *testing.T) string {
	t.Helper()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	write(t, dir, "a.txt", "one\n")
	write(t, dir, "gone.txt", "x\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "commit", "-qm", "x"}} {
		if _, err := Git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestChangesIgnoreEarlierWorkAndLeaveIndexAlone(t *testing.T) {
	dir := repo(t)
	write(t, dir, "already.txt", "dirty before the run\n")
	w, err := InPlace(dir)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "one\ntwo\n")
	write(t, dir, "new file é.txt", "diff --git inside\n")
	os.Remove(filepath.Join(dir, "gone.txt"))
	cs, err := w.Changes()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cs {
		got = append(got, c.Status+":"+c.Path)
	}
	if strings.Join(got, ",") != "modified:a.txt,deleted:gone.txt,added:new file é.txt" {
		t.Errorf("changes = %v", got)
	}
	if cs[0].Added != 1 || !strings.Contains(cs[0].Diff, "+two") {
		t.Errorf("a.txt = %+v", cs[0])
	}
	if staged, _ := Git(dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("the user's index was changed: %s", staged)
	}
}

func TestRemoveWorktree(t *testing.T) {
	const branch = "workstream/x"
	commit := func(t *testing.T, dir string) {
		if _, err := Git(dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "commit", "-qam", "y"); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		before               func(t *testing.T, repo, path string)
		keepTree, keepBranch bool
	}{
		"uncommitted work": {before: func(t *testing.T, _, path string) { write(t, path, "b.txt", "b") }},
		"commits found nowhere else": {before: func(t *testing.T, _, path string) {
			write(t, path, "a.txt", "two\n")
			commit(t, path)
		}, keepBranch: true},
		"commits another branch has": {before: func(t *testing.T, repo, path string) {
			write(t, path, "a.txt", "two\n")
			commit(t, path)
			Git(repo, "branch", "merged", branch)
		}},
		"folder already gone": {before: func(t *testing.T, _, path string) { os.RemoveAll(path) }},
		"forgotten by git": {before: func(t *testing.T, repo, path string) {
			Git(repo, "worktree", "remove", path)
			write(t, path, "left.txt", "x")
		}},
		"locked": {before: func(t *testing.T, repo, path string) { Git(repo, "worktree", "lock", path) }, keepTree: true, keepBranch: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t)
			path := filepath.Join(t.TempDir(), "wt")
			w, err := Worktree(dir, path, branch)
			if err != nil {
				t.Fatal(err)
			}
			tc.before(t, dir, path)
			if err := w.RemoveWorktree(); (err != nil) != tc.keepTree {
				t.Errorf("err = %v", err)
			}
			if _, err := os.Stat(path); (err == nil) != tc.keepTree {
				t.Errorf("worktree: %v", err)
			}
			if left, _ := Git(dir, "branch", "--list", branch); (left != "") != tc.keepBranch {
				t.Errorf("branch = %q", left)
			}
		})
	}
}

func TestRemoveWorktreeOfMissingRepo(t *testing.T) {
	dir := repo(t)
	path := filepath.Join(t.TempDir(), "wt")
	w, err := Worktree(dir, path, "workstream/x")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir + "-moved") })
	if err := w.RemoveWorktree(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("worktree: %v", err)
	}
}

func TestRemoveWorktreeLeavesWorkInPlaceAlone(t *testing.T) {
	dir := repo(t)
	w, err := InPlace(dir)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "b.txt", "b")
	if err := w.RemoveWorktree(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Error(err)
	}
}

func TestNewRefusesExistingWork(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "x", "x")
	if _, err := New("new", dir); err == nil {
		t.Error("expected an error")
	}
	if _, err := New("new", filepath.Join(dir, "fresh")); err != nil {
		t.Error(err)
	}
}

func TestFilesAreConfined(t *testing.T) {
	dir := repo(t)
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("s"), 0o644)
	os.Symlink(secret, filepath.Join(dir, "link"))
	w := Workspace{Path: dir}
	for _, p := range []string{"../x", secret, "link"} {
		if _, err := w.ReadFile(p); err == nil {
			t.Errorf("read %s", p)
		}
		if err := w.WriteFile(p, []byte("z")); err == nil {
			t.Errorf("wrote %s", p)
		}
	}
	if err := w.WriteFile("sub/../.git/config", nil); err == nil {
		t.Error("wrote inside .git")
	}
	if b, err := w.ReadFile("a.txt"); err != nil || string(b) != "one\n" {
		t.Errorf("%q %v", b, err)
	}
}

func TestCopyScaffold(t *testing.T) {
	src := t.TempDir()
	write(t, src, "stages/01/CONTEXT.md", "# Stage 1\n")
	write(t, src, "scripts/run.sh", "#!/bin/sh\necho ok\n")
	if err := os.Chmod(filepath.Join(src, "scripts/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, src, ".git/config", "ignored")
	write(t, src, "stages/.git/ignored", "ignored")

	// Clean copy into a new workspace skips .git/ and preserves permissions.
	ws, err := New("new", filepath.Join(t.TempDir(), "ws"))
	if err != nil {
		t.Fatal(err)
	}
	copied, err := ws.CopyScaffold(src, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"scripts/run.sh", "stages/01/CONTEXT.md"}
	if len(copied) != len(want) {
		t.Fatalf("copied = %v, want %v", copied, want)
	}
	for i := range want {
		if copied[i] != want[i] {
			t.Errorf("copied[%d] = %q, want %q", i, copied[i], want[i])
		}
	}
	if ws.Exists(".git/config") {
		if b, _ := ws.ReadFile(".git/config"); string(b) == "ignored" {
			t.Error(".git/config was copied from scaffold")
		}
	}
	fi, err := os.Stat(filepath.Join(ws.Path, "scripts/run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("run.sh mode = %o, want 755", fi.Mode().Perm())
	}

	// Collision refused without partial write when allowOverwrite is false.
	target := t.TempDir()
	write(t, target, "stages/01/CONTEXT.md", "existing")
	wsRepo := Workspace{Type: "repo", Path: target}
	if _, err := wsRepo.CopyScaffold(src, false); err == nil || !strings.Contains(err.Error(), "stages/01/CONTEXT.md") {
		t.Fatalf("expected collision error naming stages/01/CONTEXT.md, got %v", err)
	}
	if wsRepo.Exists("scripts/run.sh") {
		t.Error("partial write occurred after collision error")
	}
	if b, err := wsRepo.ReadFile("stages/01/CONTEXT.md"); err != nil || string(b) != "existing" {
		t.Errorf("existing file modified: %q %v", b, err)
	}

	// Symlink in scaffold is rejected.
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("secret"), 0o600)
	badSrc := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(badSrc, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.CopyScaffold(badSrc, true); err == nil {
		t.Error("expected error for symlink in scaffold")
	}
}

func TestWorktreeThatFailsPartWayLeavesNothing(t *testing.T) {
	dir := repo(t)
	hook := filepath.Join(dir, ".git", "hooks", "post-checkout")
	write(t, dir, ".git/hooks/post-checkout", "#!/bin/sh\necho hook says no >&2\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wt")
	if _, err := Worktree(dir, path, "workstream/x"); err == nil || !strings.Contains(err.Error(), "hook says no") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("worktree: %v", err)
	}
	if left, _ := Git(dir, "branch", "--list", "workstream/x"); left != "" {
		t.Errorf("branch = %q", left)
	}
	os.Remove(hook)
	if _, err := Worktree(dir, path, "workstream/x"); err != nil {
		t.Errorf("retry: %v", err)
	}
}

func TestWorktreeKeepsABranchAndFolderItDidNotMake(t *testing.T) {
	dir := repo(t)
	if _, err := Git(dir, "branch", "mine"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wt")
	if _, err := Worktree(dir, path, "mine"); err == nil {
		t.Error("used a branch that already existed")
	}
	write(t, path, "mine.txt", "x")
	if _, err := Worktree(dir, path, "other"); err == nil {
		t.Error("used a folder that already existed")
	}
	if left, _ := Git(dir, "branch", "--format=%(refname:short)", "--list", "mine", "other"); left != "mine" {
		t.Errorf("branches = %q, want mine", left)
	}
	if _, err := os.Stat(filepath.Join(path, "mine.txt")); err != nil {
		t.Error(err)
	}
}

func TestNewThatFailsPartWayLeavesNothing(t *testing.T) {
	template := t.TempDir()
	write(t, template, "config", "[broken\n")
	parent := t.TempDir()
	empty := filepath.Join(parent, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_TEMPLATE_DIR", template)
	for _, name := range []string{"fresh", "empty"} {
		if _, err := New("new", filepath.Join(parent, name)); err == nil {
			t.Fatal("a broken template was accepted")
		}
	}
	if _, err := os.Stat(filepath.Join(parent, "fresh")); !os.IsNotExist(err) {
		t.Errorf("fresh: %v", err)
	}
	if left, err := os.ReadDir(empty); err != nil || len(left) != 0 {
		t.Errorf("empty holds %v, %v", left, err)
	}
	os.Unsetenv("GIT_TEMPLATE_DIR")
	for _, name := range []string{"fresh", "empty"} {
		if _, err := New("new", filepath.Join(parent, name)); err != nil {
			t.Errorf("retry of %s: %v", name, err)
		}
	}
}

// Git finds an edit made in the same second as the index, with the size
// unchanged, only because the file is no older than the index.
func TestSnapshotSeesAnEditAsOldAsTheIndex(t *testing.T) {
	dir := repo(t)
	path := filepath.Join(dir, "same.txt")
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	write := func(text string) {
		t.Helper()
		if err := errors.Join(os.WriteFile(path, []byte(text), 0o644), os.Chtimes(path, at, at)); err != nil {
			t.Fatal(err)
		}
	}
	write("old")
	// The change time cannot be set, so it is left out of the comparison.
	for _, args := range [][]string{{"config", "core.trustctime", "false"}, {"add", "-A"}} {
		if _, err := Git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(dir, ".git", "index"), at, at); err != nil {
		t.Fatal(err)
	}
	before, err := Snapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	write("new")
	after, err := Snapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Error("the snapshot missed the edit")
	}
}
