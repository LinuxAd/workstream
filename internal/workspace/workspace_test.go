package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
