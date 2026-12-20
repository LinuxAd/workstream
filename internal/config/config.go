// Package config loads and saves Workstream's settings.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	ProjectsDir    string             `yaml:"projects_dir" json:"projects_dir"`
	Editor         string             `yaml:"editor" json:"editor"`
	Terminal       string             `yaml:"terminal" json:"terminal"`
	DefaultHarness string             `yaml:"default_harness" json:"default_harness"`
	DefaultModel   string             `yaml:"default_model" json:"default_model"`
	MaxParallel    int                `yaml:"max_parallel" json:"max_parallel"`
	Notifications  bool               `yaml:"notifications" json:"notifications"`
	ClaudeHooks    bool               `yaml:"claude_hooks" json:"claude_hooks"`
	Telemetry      bool               `yaml:"telemetry" json:"telemetry"`
	Sources        []Source           `yaml:"sources" json:"sources"`
	Harnesses      map[string]Harness `yaml:"harnesses" json:"harnesses"`
}

const (
	TerminalSystem = "system" // whatever macOS opens .command files with
	TerminalHerdr  = "herdr"
)

// Source is a place workflows come from. Exactly one of URL and Path is set.
type Source struct {
	Name string `yaml:"name" json:"name"`
	URL  string `yaml:"url,omitempty" json:"url,omitempty"`
	Path string `yaml:"path,omitempty" json:"path,omitempty"`
}

type Harness struct {
	Command []string `yaml:"command" json:"command"`
}

// Store holds the current settings and keeps them on disk.
type Store struct {
	Home string
	mu   sync.Mutex
	c    Config
}

func Open(home string) (*Store, error) {
	s := &Store{Home: home, c: Config{
		ProjectsDir: defaultProjects(), Editor: "code", Terminal: TerminalSystem, DefaultHarness: "claude", MaxParallel: 4, Notifications: true,
	}}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(b, &s.c); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path(), err)
	}
	if err := s.c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path(), err)
	}
	return s, nil
}

func defaultProjects() string {
	home, _ := os.UserHomeDir()
	if st, err := os.Stat(filepath.Join(home, "repos")); err == nil && st.IsDir() {
		return "~/repos"
	}
	return "~/workstream"
}

func (s *Store) path() string { return filepath.Join(s.Home, "config.yaml") }

func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c
}

// Update changes the settings through fn, saving only a valid result.
func (s *Store) Update(fn func(*Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.c
	c.Sources = append([]Source(nil), s.c.Sources...)
	if err := fn(&c); err != nil {
		return err
	}
	if err := c.check(); err != nil {
		return err
	}
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.path(), b, 0o600); err != nil {
		return err
	}
	s.c = c
	return nil
}

func (c Config) check() error {
	if c.MaxParallel < 1 || c.MaxParallel > 16 {
		return errors.New("The number of agents at once must be between 1 and 16")
	}
	if strings.TrimSpace(c.ProjectsDir) == "" {
		return errors.New("Choose a projects folder")
	}
	if c.Terminal != TerminalSystem && c.Terminal != TerminalHerdr {
		return fmt.Errorf("There is no support for the terminal %q", c.Terminal)
	}
	for name, h := range c.Harnesses {
		if name == "claude" {
			return errors.New(`"claude" is built in. Choose another name for this harness`)
		}
		if len(h.Command) == 0 {
			return fmt.Errorf("The harness %q needs a command", name)
		}
	}
	if _, ok := c.Harnesses[c.DefaultHarness]; !ok && c.DefaultHarness != "claude" {
		return fmt.Errorf("There is no harness called %q", c.DefaultHarness)
	}
	return nil
}

// Expand resolves a leading ~ and makes the path absolute.
func Expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[1:])
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}
