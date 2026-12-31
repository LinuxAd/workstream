// Package workspace prepares the directories that runs work in, and reports
// what changed in them.
package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Workspace struct {
	Type   string `json:"type"`
	Path   string `json:"path"`
	Repo   string `json:"repo,omitempty"`   // the original repo, when Path is a worktree
	Branch string `json:"branch,omitempty"` // the worktree's branch
	Base   string `json:"base"`             // git tree of the starting contents

	existed bool // New was given a folder that was already there
}

// Git runs git in dir and returns its trimmed output.
func Git(dir string, args ...string) (string, error) {
	return git(dir, nil, args...)
}

func git(dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes"), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// Free reports whether New can make a project at path: nothing is there, or
// only an empty folder.
func Free(path string) (bool, error) {
	entries, err := os.ReadDir(path)
	if err == nil {
		return len(entries) == 0, nil
	}
	_, err = os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// New creates an empty project with its own repository.
func New(kind, path string) (Workspace, error) {
	free, err := Free(path)
	if err != nil {
		return Workspace{}, err
	}
	if !free {
		return Workspace{}, fmt.Errorf("%s already exists and is not empty", path)
	}
	_, err = os.Stat(path)
	w := Workspace{Type: kind, Path: path, existed: err == nil}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return Workspace{}, err
	}
	if _, err := Git(path, "init", "-q"); err != nil {
		return Workspace{}, errors.Join(err, w.Discard())
	}
	if w.Base, err = Snapshot(path); err != nil {
		return Workspace{}, errors.Join(err, w.Discard())
	}
	return w, nil
}

// InPlace works directly in an existing repo.
func InPlace(repo string) (Workspace, error) {
	root, err := repoRoot(repo)
	if err != nil {
		return Workspace{}, err
	}
	base, err := Snapshot(root)
	return Workspace{Type: "repo", Path: root, Base: base}, err
}

// Worktree checks out a new branch of repo at path, so a run cannot disturb
// the user's own working copy.
// The branch starts at from, or else at what is checked out.
func Worktree(repo, path, branch string, from ...string) (Workspace, error) {
	root, err := repoRoot(repo)
	if err != nil {
		return Workspace{}, err
	}
	if _, err := Git(root, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return Workspace{}, fmt.Errorf("%s has no commits yet, so it cannot have a worktree. Commit something, or work in place", root)
	}
	// Git can fail after making the branch and folder, so they must be known to be new.
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return Workspace{}, errors.Join(fmt.Errorf("%s already exists", path), err)
	}
	if hasBranch(root, branch) {
		return Workspace{}, fmt.Errorf("%s already has a branch named %s", root, branch)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Workspace{}, err
	}
	w := Workspace{Type: "repo", Path: path, Repo: root, Branch: branch}
	if _, err := Git(root, append([]string{"worktree", "add", "-q", "-b", branch, path}, from...)...); err != nil {
		return Workspace{}, errors.Join(err, w.Discard())
	}
	if w.Base, err = Snapshot(path); err != nil {
		return Workspace{}, errors.Join(err, w.Discard())
	}
	return w, nil
}

func hasBranch(repo, branch string) bool {
	_, err := Git(repo, "rev-parse", "--verify", "-q", "refs/heads/"+branch)
	return err == nil
}

// Discard undoes New or Worktree for a run that never started. It does nothing
// to a repo worked on in place.
func (w Workspace) Discard() error {
	switch {
	case w.Repo != "":
		if err := os.RemoveAll(w.Path); err != nil {
			return err
		}
		// This fails if git never recorded the worktree. If it is still recorded,
		// git refuses to delete the branch below.
		Git(w.Repo, "worktree", "remove", "--force", "--force", w.Path)
		if !hasBranch(w.Repo, w.Branch) {
			return nil
		}
		_, err := Git(w.Repo, "branch", "-D", w.Branch)
		return err
	case w.Type == "repo" || w.Path == "":
		return nil
	case !w.existed:
		return os.RemoveAll(w.Path)
	}
	entries, err := os.ReadDir(w.Path)
	for _, e := range entries {
		err = errors.Join(err, os.RemoveAll(filepath.Join(w.Path, e.Name())))
	}
	return err
}

// RemoveWorktree deletes a worktree and any uncommitted work in it. Its branch
// goes too, unless it holds commits that no other branch, tag or remote has.
func (w Workspace) RemoveWorktree() error {
	if w.Repo == "" {
		return nil
	}
	if _, err := Git(w.Repo, "worktree", "remove", "--force", w.Path); err != nil {
		// A worktree git still recognises was refused for a reason, such as a lock.
		if _, unknown := Git("", "--git-dir="+filepath.Join(w.Path, ".git"), "rev-parse"); unknown == nil {
			return err
		}
		// Otherwise at most plain files are left: the repo has gone, or an
		// earlier removal was cut short after git forgot the worktree.
		if err := os.RemoveAll(w.Path); err != nil {
			return err
		}
	}
	// With the worktree gone, failing to tidy the branch only means keeping it.
	unique, err := Git(w.Repo, "rev-list", "--count", "refs/heads/"+w.Branch, "--not", "--exclude="+w.Branch, "--branches", "--tags", "--remotes")
	if err == nil && unique == "0" {
		Git(w.Repo, "branch", "-D", w.Branch)
	}
	return nil
}

func repoRoot(path string) (string, error) {
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%s is not a folder", path)
	}
	root, err := Git(path, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not a git repository", path)
	}
	return root, nil
}

// withIndex calls fn with a temporary index holding the current contents of
// dir, leaving the real index alone.
func withIndex(dir string, fn func(env []string) error) error {
	tmp, err := os.MkdirTemp("", "workstream-index")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	index := filepath.Join(tmp, "index")
	// Starting from the real index lets git skip files that have not changed.
	real, err := Git(dir, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	if st, err := os.Stat(real); err == nil {
		b, err := os.ReadFile(real)
		if err != nil {
			return err
		}
		if err := os.WriteFile(index, b, 0o600); err != nil {
			return err
		}
		// Git rereads files at least as new as the index, as they may have changed
		// since. A copy that looked newer would hide those edits.
		if err := os.Chtimes(index, st.ModTime(), st.ModTime()); err != nil {
			return err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err := git(dir, env, "add", "-A"); err != nil {
		return err
	}
	return fn(env)
}

// Snapshot records the contents of dir as a git tree and returns its id.
func Snapshot(dir string) (tree string, err error) {
	err = withIndex(dir, func(env []string) error {
		tree, err = git(dir, env, "write-tree")
		return err
	})
	return tree, err
}

type Change struct {
	Path    string `json:"path"`
	Status  string `json:"status"` // added, modified, deleted
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
	Diff    string `json:"diff"`
}

const maxFileDiff = 200 * 1024

// Changes lists the differences between the base snapshot and now.
func (w Workspace) Changes() ([]Change, error) {
	changes := []Change{}
	err := withIndex(w.Path, func(env []string) error {
		diff := func(args ...string) (string, error) {
			return git(w.Path, env, append([]string{"-c", "core.quotepath=off", "diff", "--cached", "--no-renames", "--no-color", "--no-ext-diff"}, append(args, w.Base)...)...)
		}
		status, err := diff("--name-status", "-z")
		if err != nil {
			return err
		}
		nums, err := diff("--numstat", "-z")
		if err != nil {
			return err
		}
		patch, err := diff()
		if err != nil {
			return err
		}
		byPath := map[string]*Change{}
		parts := strings.Split(status, "\x00")
		for i := 0; i+1 < len(parts); i += 2 {
			c := Change{Path: parts[i+1], Status: map[string]string{"A": "added", "D": "deleted"}[parts[i]]}
			if c.Status == "" {
				c.Status = "modified"
			}
			changes = append(changes, c)
		}
		for i := range changes {
			byPath[changes[i].Path] = &changes[i]
		}
		for _, line := range strings.Split(nums, "\x00") {
			f := strings.SplitN(line, "\t", 3)
			if len(f) == 3 && byPath[f[2]] != nil {
				c := byPath[f[2]]
				c.Binary = f[0] == "-"
				c.Added, _ = strconv.Atoi(f[0])
				c.Deleted, _ = strconv.Atoi(f[1])
			}
		}
		// Git writes one section per file, in the same order as --name-status.
		sections := strings.Split("\n"+patch, "\ndiff --git ")[1:]
		for i, s := range sections {
			if i >= len(changes) {
				break
			}
			if _, hunks, ok := strings.Cut(s, "\n@@"); ok {
				d := "@@" + hunks
				if len(d) > maxFileDiff {
					d = strings.ToValidUTF8(d[:maxFileDiff], "") + "\n… diff shortened"
				}
				changes[i].Diff = d
			}
		}
		return nil
	})
	return changes, err
}

// Diff compares two versions of a text file, in the same form as Changes.
func Diff(path, before, after string) (Change, error) {
	c := Change{Path: path, Status: "modified"}
	dir, err := os.MkdirTemp("", "workstream-diff")
	if err != nil {
		return c, err
	}
	defer os.RemoveAll(dir)
	for name, text := range map[string]string{"before": before, "after": after} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return c, err
		}
	}
	cmd := exec.Command("git", "diff", "--no-index", "--text", "--no-color", "--no-ext-diff", "before", "after")
	cmd.Dir = dir
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) { // 1 means they differ
		return c, fmt.Errorf("git diff: %w", err)
	}
	_, hunks, ok := strings.Cut(string(out), "\n@@")
	if !ok {
		return c, nil
	}
	c.Diff = "@@" + strings.TrimRight(hunks, "\n")
	for _, line := range strings.Split(c.Diff, "\n") {
		if strings.HasPrefix(line, "+") {
			c.Added++
		} else if strings.HasPrefix(line, "-") {
			c.Deleted++
		}
	}
	return c, nil
}

type File struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// Files lists everything git would track, plus new files, up to a limit.
func (w Workspace) Files() ([]File, error) {
	out, err := Git(w.Path, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	files := []File{}
	seen := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		if p == "" || seen[p] || len(files) >= 5000 {
			continue
		}
		seen[p] = true
		if st, err := os.Lstat(filepath.Join(w.Path, p)); err == nil && st.Mode().IsRegular() {
			files = append(files, File{p, st.Size()})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// MaxFile is the largest file that can be read or written through the app.
const MaxFile = 2 << 20

// ReadFile and WriteFile use os.Root, which stops paths and symlinks from
// leading outside the workspace.
func (w Workspace) ReadFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(w.Path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if len(b) > MaxFile {
		return nil, errors.New("the file is too large to show")
	}
	return b, err
}

func (w Workspace) WriteFile(path string, data []byte) error {
	if first, _, _ := strings.Cut(filepath.ToSlash(filepath.Clean(path)), "/"); strings.EqualFold(first, ".git") {
		return errors.New("files inside .git cannot be edited")
	}
	root, err := os.OpenRoot(w.Path)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFile(path, data, 0o644)
}

func (w Workspace) Exists(path string) bool {
	root, err := os.OpenRoot(w.Path)
	if err != nil {
		return false
	}
	defer root.Close()
	_, err = root.Stat(path)
	return err == nil
}

// Stat returns file metadata for a workspace-relative path using os.Root,
// rejecting paths and symlinks that escape the workspace.
func (w Workspace) Stat(path string) (os.FileInfo, error) {
	root, err := os.OpenRoot(w.Path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Stat(path)
}

// CopyScaffold copies all regular files from src into the workspace, preserving
// relative directories and file permissions while skipping .git/. Symlinks and
// paths escaping src or the workspace are rejected. When allowOverwrite is
// false, any colliding destination path fails before writing anything.
func (w Workspace) CopyScaffold(src string, allowOverwrite bool) ([]string, error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("scaffold %s: %w", src, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("scaffold %s is not a directory", src)
	}
	evalSrc, err := filepath.EvalSymlinks(src)
	if err != nil {
		return nil, fmt.Errorf("scaffold %s: %w", src, err)
	}

	type scaffoldFile struct {
		rel  string
		path string
		mode fs.FileMode
	}
	var files []scaffoldFile
	err = filepath.WalkDir(evalSrc, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(evalSrc, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if strings.EqualFold(d.Name(), ".git") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("scaffold path %q escapes source root", slash)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("scaffold contains unsupported symlink %q", slash)
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("scaffold path %q is not a regular file", slash)
		}
		files = append(files, scaffoldFile{rel: rel, path: p, mode: fi.Mode().Perm()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })

	root, err := os.OpenRoot(w.Path)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	if !allowOverwrite {
		var collisions []string
		for _, f := range files {
			_, err := root.Lstat(f.rel)
			if err == nil {
				collisions = append(collisions, filepath.ToSlash(f.rel))
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("checking %s: %w", filepath.ToSlash(f.rel), err)
			}
		}
		if len(collisions) > 0 {
			return nil, fmt.Errorf("scaffold would overwrite existing files: %s", strings.Join(collisions, ", "))
		}
	}

	copied := make([]string, 0, len(files))
	for _, f := range files {
		if dir := filepath.Dir(f.rel); dir != "." {
			if err := mkdirAllRoot(root, dir); err != nil {
				return nil, err
			}
		}
		data, err := os.ReadFile(f.path)
		if err != nil {
			return nil, err
		}
		out, err := root.OpenFile(f.rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.mode)
		if err != nil {
			return nil, err
		}
		if _, err := out.Write(data); err != nil {
			out.Close()
			return nil, err
		}
		if err := out.Chmod(f.mode); err != nil {
			out.Close()
			return nil, err
		}
		if err := out.Close(); err != nil {
			return nil, err
		}
		copied = append(copied, filepath.ToSlash(f.rel))
	}
	return copied, nil
}

func mkdirAllRoot(root *os.Root, dir string) error {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(dir)), "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		err := root.Mkdir(filepath.FromSlash(cur), 0o755)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}
