// Package config loads and saves Workstream's settings.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/LinuxAd/workstream/internal/harness"
	"go.yaml.in/yaml/v3"
)

type Config struct {
	ProjectsDir    string `yaml:"projects_dir" json:"projects_dir"`
	Editor         string `yaml:"editor" json:"editor"`
	Terminal       string `yaml:"terminal" json:"terminal"`
	DefaultHarness string `yaml:"default_harness" json:"default_harness"`
	DefaultModel   string `yaml:"default_model" json:"default_model"`
	// Who makes Yolo decisions. Both empty means each step's own agent.
	DecisionHarness string `yaml:"decision_harness,omitempty" json:"decision_harness"`
	DecisionModel   string `yaml:"decision_model,omitempty" json:"decision_model"`
	// Ladder is what the model "ladder" means: agents to try, cheapest first.
	Ladder          []Rung             `yaml:"ladder,omitempty" json:"ladder"`
	MaxParallel     int                `yaml:"max_parallel" json:"max_parallel"`
	Notifications   bool               `yaml:"notifications" json:"notifications"`
	ClaudeHooks     bool               `yaml:"claude_hooks" json:"claude_hooks"`
	Telemetry       bool               `yaml:"telemetry" json:"telemetry"`
	LANPassword     string             `yaml:"lan_password,omitempty" json:"-"`
	MetricsToken    string             `yaml:"metrics_token,omitempty" json:"-"` // lets a monitor on the network read /metrics only
	Sources         []Source           `yaml:"sources" json:"sources"`
	PiModels        map[string]string  `yaml:"pi_models" json:"pi_models"` // Pi's names for haiku, sonnet and opus
	Harnesses       map[string]Harness `yaml:"harnesses" json:"harnesses"`
	MaxParallelFree int                `yaml:"max_parallel_free" json:"max_parallel_free"` // of MaxParallel, how many may use free models
	// FreeModels replaces openrouter/free for Pi: the first is used, then each
	// of the others in order when one is rate limited.
	FreeModels   []string `yaml:"free_models,omitempty" json:"free_models"`
	RunBudgetUSD float64  `yaml:"run_budget_usd,omitempty" json:"run_budget_usd"` // cap for new runs; 0 is none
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

// Rung is one step of the model ladder.
type Rung struct {
	Harness string `yaml:"harness" json:"harness"`
	Model   string `yaml:"model" json:"model"`
}

type Harness struct {
	Command []string `yaml:"command" json:"command"`
}

// Builtin reports whether a harness needs no command in the settings. A custom
// command may still be called "pi", and then replaces the built-in one.
func Builtin(name string) bool { return harness.IsBuiltin(name) }

// Store holds the current settings and keeps them on disk.
type Store struct {
	Home string
	mu   sync.Mutex
	c    Config
}

func Open(home string) (*Store, error) {
	s := &Store{Home: home, c: Config{
		ProjectsDir: defaultProjects(), Editor: "code", Terminal: TerminalSystem, DefaultHarness: "claude", MaxParallel: 4, MaxParallelFree: 2, Notifications: true,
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
	// Settings used to suggest this command for Pi. It is now built in.
	if slices.Equal(s.c.Harnesses["pi"].Command, []string{"pi", "-p"}) {
		delete(s.c.Harnesses, "pi")
	}
	reg, err := harness.Load(home)
	if err != nil {
		return nil, err
	}
	if err := s.c.check(reg); err != nil {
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
	reg, err := harness.Load(s.Home)
	if err != nil {
		return err
	}
	if err := c.check(reg); err != nil {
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

func (c Config) check(reg *harness.Registry) error {
	if reg == nil {
		reg = harness.Builtins()
	}
	if c.MaxParallel < 1 || c.MaxParallel > 16 {
		return errors.New("The number of agents at once must be between 1 and 16")
	}
	if c.MaxParallelFree < 1 || c.MaxParallelFree > 16 {
		return errors.New("The number of free agents at once must be between 1 and 16")
	}
	if len(c.FreeModels) > 3 {
		return errors.New("Choose at most 3 free models")
	}
	for _, m := range c.FreeModels {
		if !strings.HasPrefix(m, "openrouter/") || !strings.HasSuffix(m, ":free") {
			return fmt.Errorf("%q is not a free OpenRouter model. Use a name like openrouter/vendor/model:free", m)
		}
	}
	if c.RunBudgetUSD < 0 {
		return errors.New("The spending cap cannot be negative")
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
	exists := func(name string) bool {
		if _, ok := c.Harnesses[name]; ok {
			return true
		}
		return reg.Has(name)
	}
	if !exists(c.DefaultHarness) {
		return fmt.Errorf("There is no harness called %q", c.DefaultHarness)
	}
	if c.DecisionHarness != "" && !exists(c.DecisionHarness) {
		return fmt.Errorf("There is no harness called %q", c.DecisionHarness)
	}
	for _, r := range c.Ladder {
		if !exists(r.Harness) {
			return fmt.Errorf("The model ladder uses a harness that does not exist: %q", r.Harness)
		}
		if m := strings.TrimSpace(r.Model); m == "" || m == "ladder" {
			return errors.New("Every rung of the model ladder needs a model other than \"ladder\"")
		}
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
