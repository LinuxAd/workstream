package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func open(t *testing.T, yaml string) *Store {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOldPiSuggestionIsDropped(t *testing.T) {
	s := open(t, "default_harness: pi\nharnesses:\n  pi: {command: [pi, -p]}\n  other: {command: [other]}\n")
	c := s.Get()
	if _, ok := c.Harnesses["pi"]; ok || len(c.Harnesses) != 1 || c.DefaultHarness != "pi" {
		t.Fatalf("config = %+v", c)
	}
	// The next save writes it, and the result still opens.
	if err := s.Update(func(c *Config) error { c.PiModels = map[string]string{"opus": "a/b"}; return nil }); err != nil {
		t.Fatal(err)
	}
	s, err := Open(s.Home)
	if err != nil {
		t.Fatal(err)
	}
	if c := s.Get(); len(c.Harnesses) != 1 || c.DefaultHarness != "pi" || c.PiModels["opus"] != "a/b" {
		t.Errorf("saved config = %+v", c)
	}
}

func TestCustomPiCommandIsKept(t *testing.T) {
	c := open(t, "default_harness: pi\nharnesses: {pi: {command: [pi, -p, --model, x]}}\n").Get()
	if got := c.Harnesses["pi"].Command; !slices.Equal(got, []string{"pi", "-p", "--model", "x"}) {
		t.Errorf("command = %q", got)
	}
}

func TestPiIsBuiltIn(t *testing.T) {
	if c := open(t, "default_harness: pi\n").Get(); c.DefaultHarness != "pi" {
		t.Errorf("default = %q", c.DefaultHarness)
	}
	if !Builtin("pi") || !Builtin("claude") || Builtin("codex") {
		t.Error("only claude and pi are built in")
	}
}

func TestUnknownDecisionHarness(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) error { c.DecisionHarness = "nope"; return nil }); err == nil {
		t.Fatal("unknown decision harness was accepted")
	}
	if err := s.Update(func(c *Config) error { c.DecisionHarness, c.DecisionModel = "pi", "cheap"; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestLadder(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		rung Rung
		ok   bool
	}{
		{Rung{"pi", "openrouter/free"}, true},
		{Rung{"nope", "sonnet"}, false},
		{Rung{"claude", " "}, false},
		{Rung{"claude", "ladder"}, false},
	} {
		err := s.Update(func(c *Config) error { c.Ladder = []Rung{tc.rung}; return nil })
		if (err == nil) != tc.ok {
			t.Errorf("%+v: err = %v", tc.rung, err)
		}
	}
}

func TestFreeModelSettings(t *testing.T) {
	s := open(t, "max_parallel: 4\n")
	if c := s.Get(); c.MaxParallelFree != 2 {
		t.Fatalf("max_parallel_free = %d, want 2", c.MaxParallelFree)
	}
	const good = "openrouter/a/b:free"
	for name, change := range map[string]func(*Config){
		"none at once":   func(c *Config) { c.MaxParallelFree = 0 },
		"too many":       func(c *Config) { c.MaxParallelFree = 17 },
		"four models":    func(c *Config) { c.FreeModels = []string{good, good, good, good} },
		"not OpenRouter": func(c *Config) { c.FreeModels = []string{"a/b:free"} },
		"not free":       func(c *Config) { c.FreeModels = []string{"openrouter/free"} },
	} {
		if s.Update(func(c *Config) error { change(c); return nil }) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := s.Update(func(c *Config) error { c.FreeModels, c.MaxParallelFree = []string{good}, 16; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestUserPluginManifestAccepted(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "harnesses")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "aider.yaml"), []byte("name: aider\ncommand: [aider, '{{prompt}}']\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) error {
		c.DefaultHarness = "aider"
		c.DecisionHarness = "aider"
		c.Ladder = []Rung{{Harness: "aider", Model: "sonnet"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
