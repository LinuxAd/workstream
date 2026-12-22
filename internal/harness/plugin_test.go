package harness

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuiltinPlugins(t *testing.T) {
	reg := Builtins()
	plugins := reg.Plugins()
	if len(plugins) != 2 {
		t.Fatalf("got %d built-in plugins, want 2: %+v", len(plugins), plugins)
	}
	claude, ok := reg.Get("claude")
	if !ok || !claude.Builtin || claude.Source != "builtin" || claude.Kind != "claude" || claude.Permissions != "all" {
		t.Fatalf("claude plugin = %+v, ok=%v", claude, ok)
	}
	if !slices.Equal(claude.Efforts, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("claude efforts = %v", claude.Efforts)
	}
	pi, ok := reg.Get("pi")
	if !ok || !pi.Builtin || pi.Source != "builtin" || pi.Kind != "pi" || pi.Permissions != "read" || !pi.SupportsFree {
		t.Fatalf("pi plugin = %+v, ok=%v", pi, ok)
	}
	if len(pi.Models) == 0 || pi.Models[0].Value != "openrouter/auto-code" {
		t.Fatalf("pi models = %+v", pi.Models)
	}
	if got := reg.TakeOver("claude", "abc"); !slices.Equal(got, []string{"claude", "--resume", "abc"}) {
		t.Fatalf("claude take_over = %v", got)
	}
	if got := reg.TakeOver("pi", "xyz"); !slices.Equal(got, []string{"pi", "--session", "xyz"}) {
		t.Fatalf("pi take_over = %v", got)
	}
}

func TestUserPluginLoadAndOverride(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "harnesses")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `name: aider
label: Aider
kind: command
command: [aider, --model, "{{model}}", --effort, "{{effort}}", "{{prompt}}"]
take_over: [aider, --resume, "{{session}}"]
permissions: read
efforts: [low, high]
models:
  - value: sonnet
    label: Fast coding
`
	if err := os.WriteFile(filepath.Join(dir, "aider.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	piOverride := `name: pi
label: Custom Pi
kind: command
command: [my-pi, "{{prompt}}"]
`
	if err := os.WriteFile(filepath.Join(dir, "pi.yml"), []byte(piOverride), 0o600); err != nil {
		t.Fatal(err)
	}

	reg, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	aider, ok := reg.Get("aider")
	if !ok || aider.Builtin || aider.Source != "user" || aider.Label != "Aider" || aider.Resumes || aider.Permissions != "read" {
		t.Fatalf("aider = %+v, ok=%v", aider, ok)
	}
	if got := reg.TakeOver("aider", "sess-1"); !slices.Equal(got, []string{"aider", "--resume", "sess-1"}) {
		t.Fatalf("aider take_over = %v", got)
	}
	if !slices.Equal(aider.Efforts, []string{"low", "high"}) {
		t.Fatalf("aider efforts = %v", aider.Efforts)
	}
	pi, ok := reg.Get("pi")
	if !ok || pi.Builtin || pi.Source != "user" || pi.Label != "Custom Pi" || pi.Kind != "command" {
		t.Fatalf("overridden pi = %+v, ok=%v", pi, ok)
	}
}

func TestUserPluginRejectsClaudeOverrideAndInvalid(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"claude override", "name: claude\nkind: command\ncommand: [my-claude]\n", "built in"},
		{"missing command", "name: broken\nkind: command\n", "needs a command"},
		{"unknown kind", "name: weird\nkind: magic\ncommand: [weird]\n", "unknown kind"},
		{"missing name", "kind: command\ncommand: [x]\n", "needs a name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, "harnesses")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(home); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestRegistryWithCommands(t *testing.T) {
	reg := Builtins().WithCommands(map[string][]string{
		"claude": {"ignored"},
		"pi":     {"my-pi"},
		"other":  {"other", "--model", "{{model}}"},
	})
	claude, _ := reg.Get("claude")
	if !claude.Builtin || claude.Kind != "claude" {
		t.Fatalf("claude should stay built-in: %+v", claude)
	}
	pi, _ := reg.Get("pi")
	if pi.Builtin || pi.Source != "config" || pi.Kind != "command" || pi.Permissions != "none" || pi.Resumes {
		t.Fatalf("pi should be replaced by config command: %+v", pi)
	}
	if !pi.SupportsFree || len(pi.Shorthands) == 0 || len(pi.Models) == 0 || len(pi.Efforts) == 0 || len(pi.TakeOver) == 0 {
		t.Fatalf("pi config overlay should preserve metadata: %+v", pi)
	}
	h, err := reg.Resolve(pi, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.(PiCommand); !ok {
		t.Fatalf("resolved pi command = %T, want PiCommand", h)
	}
	other, ok := reg.Get("other")
	if !ok || other.Source != "config" || other.SupportsFree {
		t.Fatalf("other = %+v, ok=%v", other, ok)
	}
}

func TestPluginValidation(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"unsupported effort", "name: x\ncommand: [x]\nefforts: [turbo]\n"},
		{"invalid permissions", "name: x\ncommand: [x]\npermissions: root\n"},
		{"command on claude kind", "name: x\nkind: claude\ncommand: [x]\n"},
		{"command on pi kind", "name: x\nkind: pi\ncommand: [x]\n"},
		{"resumes on command", "name: x\ncommand: [x]\nresumes: true\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, "harnesses")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(home); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	home := t.TempDir()
	dir := filepath.Join(home, "harnesses")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pi-alt.yaml"), []byte("name: pi-alt\nkind: pi\nbin: my-pi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := reg.Get("pi-alt")
	if !ok || p.Permissions != "read" {
		t.Fatalf("pi-alt permissions = %+v, ok=%v, want read", p, ok)
	}
}

func TestCommandExpandsEffortPlaceholder(t *testing.T) {
	c := Command{Argv: []string{"/bin/sh", "-c", `printf '%s|%s|%s' "$1" "$2" "$3"`, "--", "{{model}}", "{{effort}}", "{{prompt}}"}}
	res, err := c.Run(context.Background(), Request{Model: "m1", Effort: "high", System: "sys", Prompt: "hi"}, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	want := "m1|high|sys\n\nhi"
	if res.Output != want {
		t.Fatalf("output = %q, want %q", res.Output, want)
	}
}
