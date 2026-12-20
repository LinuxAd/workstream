// Package library reads and writes workflows in their source repositories.
package library

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/LinuxAd/multi-tasker/internal/config"
	"github.com/LinuxAd/multi-tasker/internal/workflow"
	"github.com/LinuxAd/multi-tasker/internal/workspace"
)

type Library struct {
	Config *config.Store
}

type Entry struct {
	ID       string             `json:"id"` // source/name
	Source   string             `json:"source"`
	Workflow *workflow.Workflow `json:"workflow"` // nil if the YAML cannot be read
	Issues   []workflow.Issue   `json:"issues"`
}

type Detail struct {
	Entry
	YAML string `json:"yaml"`
	Path string `json:"path"`
}

type SourceStatus struct {
	config.Source
	Dir       string   `json:"dir"`
	Error     string   `json:"error,omitempty"`
	Git       bool     `json:"git"`
	Remote    string   `json:"remote,omitempty"`
	Branch    string   `json:"branch,omitempty"`
	Ahead     int      `json:"ahead"`
	Behind    int      `json:"behind"`
	Changed   []string `json:"changed"`
	Workflows int      `json:"workflows"`
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

var ErrNotFound = errors.New("There is no such workflow or source")

func (l *Library) dir(s config.Source) string {
	if s.Path != "" {
		return config.Expand(s.Path)
	}
	return filepath.Join(l.Config.Home, "sources", s.Name)
}

func (l *Library) source(name string) (string, error) {
	for _, s := range l.Config.Get().Sources {
		if s.Name == name {
			return l.dir(s), nil
		}
	}
	return "", ErrNotFound
}

func files(dir string) []string {
	out, _ := filepath.Glob(filepath.Join(dir, "workflows", "*.yaml"))
	return out
}

// List returns every workflow in every source, including broken ones.
func (l *Library) List() []Entry {
	out := []Entry{}
	for _, s := range l.Config.Get().Sources {
		for _, f := range files(l.dir(s)) {
			name := strings.TrimSuffix(filepath.Base(f), ".yaml")
			if d, err := l.Get(s.Name, name); err == nil {
				out = append(out, d.Entry)
			}
		}
	}
	return out
}

func (l *Library) path(source, name string) (string, error) {
	dir, err := l.source(source)
	if err != nil {
		return "", err
	}
	if !namePattern.MatchString(name) {
		return "", errors.New("File names can use lowercase letters, numbers, - and _")
	}
	return filepath.Join(dir, "workflows", name+".yaml"), nil
}

func (l *Library) Get(source, name string) (Detail, error) {
	p, err := l.path(source, name)
	if err != nil {
		return Detail{}, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Detail{}, ErrNotFound
	} else if err != nil {
		return Detail{}, err
	}
	w, issues := workflow.Parse(b)
	if issues == nil {
		issues = []workflow.Issue{}
	}
	return Detail{Entry{source + "/" + name, source, w, issues}, string(b), p}, nil
}

// Save writes a workflow. With create set it refuses to replace an existing one.
func (l *Library) Save(source, name, yaml string, create bool) error {
	p, err := l.path(source, name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if create {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s already has a workflow called %s", source, name)
		} else if err != nil {
			return err
		}
		f.Close()
	}
	return os.WriteFile(p, []byte(yaml), 0o644)
}

func (l *Library) Delete(source, name string) error {
	p, err := l.path(source, name)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

func (l *Library) Sources() []SourceStatus {
	out := []SourceStatus{}
	for _, s := range l.Config.Get().Sources {
		out = append(out, l.status(s))
	}
	return out
}

func (l *Library) status(s config.Source) SourceStatus {
	dir := l.dir(s)
	st := SourceStatus{Source: s, Dir: dir, Changed: []string{}, Workflows: len(files(dir))}
	if _, err := os.Stat(dir); err != nil {
		st.Error = "The folder " + dir + " is missing"
		return st
	}
	out, err := workspace.Git(dir, "-c", "core.quotepath=off", "status", "--porcelain=v2", "--branch", "--untracked-files=all", "--", "workflows")
	if err != nil {
		return st // an ordinary folder is a valid source
	}
	st.Git = true
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			st.Branch = f[2]
		case strings.HasPrefix(line, "# branch.ab "):
			st.Ahead, _ = strconv.Atoi(strings.TrimPrefix(f[2], "+"))
			st.Behind, _ = strconv.Atoi(strings.TrimPrefix(f[3], "-"))
		case line != "" && line[0] != '#':
			st.Changed = append(st.Changed, strings.TrimSuffix(filepath.Base(f[len(f)-1]), ".yaml"))
		}
	}
	st.Remote, _ = workspace.Git(dir, "remote", "get-url", "origin")
	return st
}

// Add registers a source, cloning it first if it is a URL.
func (l *Library) Add(s config.Source) error {
	s.URL, s.Path = strings.TrimSpace(s.URL), strings.TrimSpace(s.Path)
	if (s.URL == "") == (s.Path == "") {
		return errors.New("Give either a git URL or a folder")
	}
	if s.Name == "" {
		s.Name = strings.ToLower(strings.TrimSuffix(filepath.Base(s.URL+s.Path), ".git"))
	}
	if !namePattern.MatchString(s.Name) {
		return errors.New("Source names can use lowercase letters, numbers, - and _")
	}
	if _, err := l.source(s.Name); err == nil {
		return fmt.Errorf("There is already a source called %q", s.Name)
	}
	dir := l.dir(s)
	if s.URL != "" {
		// A clone left over from a source that was removed may hold unpushed work.
		if _, err := os.Stat(dir); err == nil {
			return fmt.Errorf("%s already exists. Move it away, or add it as a folder", dir)
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return err
		}
		if _, err := workspace.Git(l.Config.Home, "clone", "-q", "--", s.URL, dir); err != nil {
			return err
		}
	} else if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	return l.Config.Update(func(c *config.Config) error {
		c.Sources = append(c.Sources, s)
		return nil
	})
}

// Remove forgets a source. Its files stay where they are.
func (l *Library) Remove(name string) error {
	return l.Config.Update(func(c *config.Config) error {
		for i, s := range c.Sources {
			if s.Name == name {
				c.Sources = append(c.Sources[:i], c.Sources[i+1:]...)
				return nil
			}
		}
		return ErrNotFound
	})
}

// Sync brings in new commits. It never merges or discards local work.
func (l *Library) Sync(name string) error {
	dir, err := l.source(name)
	if err != nil {
		return err
	}
	if _, err := workspace.Git(dir, "fetch", "-q", "origin"); err != nil {
		return err
	}
	if _, err := workspace.Git(dir, "rev-parse", "-q", "--verify", "@{upstream}"); err != nil {
		return nil // nothing has been pushed yet
	}
	if _, err := workspace.Git(dir, "merge", "-q", "--ff-only", "@{upstream}"); err != nil {
		return fmt.Errorf("The remote has changes that clash with yours. Resolve them in %s (%w)", dir, err)
	}
	return nil
}

// Publish commits changed workflows and pushes if there is a remote.
func (l *Library) Publish(name, message string) error {
	dir, err := l.source(name)
	if err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return errors.New("Write a commit message")
	}
	if _, err := workspace.Git(dir, "add", "-A", "--", "workflows"); err != nil {
		return err
	}
	if _, err := workspace.Git(dir, "diff", "--cached", "--quiet", "--", "workflows"); err != nil {
		if _, err := workspace.Git(dir, "commit", "-q", "-m", message, "--", "workflows"); err != nil {
			return err
		}
	}
	return l.Push(name)
}

func (l *Library) Push(name string) error {
	dir, err := l.source(name)
	if err != nil {
		return err
	}
	if _, err := workspace.Git(dir, "remote", "get-url", "origin"); err != nil {
		return nil
	}
	if _, err := workspace.Git(dir, "push", "-q", "-u", "origin", "HEAD"); err != nil {
		return fmt.Errorf("Committed, but the push failed: %w", err)
	}
	return nil
}
