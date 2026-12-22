package harness

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

//go:embed plugins/*.yaml
var builtinPluginsFS embed.FS

// ModelChoice is a suggested model for a harness plugin.
type ModelChoice struct {
	Value string `yaml:"value" json:"value"`
	Label string `yaml:"label,omitempty" json:"label,omitempty"`
}

// Plugin describes a harness implementation, its capabilities, and its
// model/effort metadata. Built-in manifests live under plugins/*.yaml; user
// manifests under $WORKSTREAM_HOME/harnesses/*.yaml can add new harnesses or
// override non-protected ones.
type Plugin struct {
	Name         string        `yaml:"name" json:"name"`
	Label        string        `yaml:"label,omitempty" json:"label,omitempty"`
	Kind         string        `yaml:"kind,omitempty" json:"kind,omitempty"` // "claude", "pi", or "command" (default)
	Bin          string        `yaml:"bin,omitempty" json:"bin,omitempty"`
	Missing      string        `yaml:"missing,omitempty" json:"missing,omitempty"`
	Command      []string      `yaml:"command,omitempty" json:"command,omitempty"`
	TakeOver     []string      `yaml:"take_over,omitempty" json:"take_over,omitempty"`
	Resumes      bool          `yaml:"resumes,omitempty" json:"resumes,omitempty"`
	Permissions  string        `yaml:"permissions,omitempty" json:"permissions,omitempty"` // "all", "read", or "none"
	Shorthands   []string      `yaml:"shorthands,omitempty" json:"shorthands,omitempty"`
	Models       []ModelChoice `yaml:"models,omitempty" json:"models,omitempty"`
	Efforts      []string      `yaml:"efforts,omitempty" json:"efforts,omitempty"`
	SupportsFree bool          `yaml:"supports_free,omitempty" json:"supports_free,omitempty"`
	Builtin      bool          `yaml:"-" json:"builtin"`
	Source       string        `yaml:"-" json:"source,omitempty"` // "builtin", "user", or "config"
}

// Executable returns the program name looked up to see whether the harness is installed.
func (p Plugin) Executable() string {
	if p.Bin != "" {
		return p.Bin
	}
	if len(p.Command) > 0 {
		return p.Command[0]
	}
	return ""
}

func (p Plugin) clone() Plugin {
	out := p
	out.Command = slices.Clone(p.Command)
	out.TakeOver = slices.Clone(p.TakeOver)
	out.Shorthands = slices.Clone(p.Shorthands)
	out.Models = slices.Clone(p.Models)
	out.Efforts = slices.Clone(p.Efforts)
	return out
}

var validEfforts = []string{"low", "medium", "high", "xhigh", "max"}
var validPermissions = []string{"all", "read", "none"}

func (p *Plugin) normalize() error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return errors.New("harness plugin needs a name")
	}
	if p.Label == "" {
		p.Label = p.Name
	}
	p.Kind = strings.TrimSpace(p.Kind)
	if p.Kind == "" {
		p.Kind = "command"
	}
	switch p.Kind {
	case "claude", "pi":
		if len(p.Command) > 0 {
			return fmt.Errorf("harness plugin %q of kind %q uses bin, not command", p.Name, p.Kind)
		}
	case "command":
		if len(p.Command) == 0 {
			return fmt.Errorf("harness plugin %q needs a command", p.Name)
		}
		if p.Resumes {
			return fmt.Errorf("harness plugin %q of kind %q does not support resuming", p.Name, p.Kind)
		}
	default:
		return fmt.Errorf("harness plugin %q has unknown kind %q", p.Name, p.Kind)
	}
	if p.Permissions == "" {
		switch p.Kind {
		case "claude":
			p.Permissions = "all"
		case "pi":
			p.Permissions = "read"
		default:
			p.Permissions = "none"
		}
	}
	if !slices.Contains(validPermissions, p.Permissions) {
		return fmt.Errorf("harness plugin %q has unknown permissions %q (use all, read, or none)", p.Name, p.Permissions)
	}
	for _, e := range p.Efforts {
		if !slices.Contains(validEfforts, e) {
			return fmt.Errorf("harness plugin %q has unsupported effort %q (use low, medium, high, xhigh, or max)", p.Name, e)
		}
	}
	return nil
}

// ResolveOptions supplies runtime callbacks and settings when turning a Plugin
// into an executable Harness.
type ResolveOptions struct {
	Find        func(bin, missing string) (string, error)
	ClaudeHooks bool
	OnRateLimit func(ClaudeUsage)
	PiModels    map[string]string
	FreeModels  []string
}

// Registry resolves built-in, user-supplied, and config.yaml harnesses.
type Registry struct {
	plugins map[string]Plugin
	order   []string
}

var builtinRegistry = mustLoadBuiltins()

func mustLoadBuiltins() *Registry {
	r := &Registry{plugins: map[string]Plugin{}}
	entries, err := fs.ReadDir(builtinPluginsFS, "plugins")
	if err != nil {
		panic(err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		if e.IsDir() || !isYAML(e.Name()) {
			continue
		}
		b, err := builtinPluginsFS.ReadFile("plugins/" + e.Name())
		if err != nil {
			panic(err)
		}
		var p Plugin
		if err := yaml.Unmarshal(b, &p); err != nil {
			panic(fmt.Errorf("builtin harness plugin %s: %w", e.Name(), err))
		}
		if err := p.normalize(); err != nil {
			panic(fmt.Errorf("builtin harness plugin %s: %w", e.Name(), err))
		}
		p.Builtin = true
		p.Source = "builtin"
		r.set(p)
	}
	return r
}

func isYAML(name string) bool {
	return strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
}

// Builtins returns a copy of the built-in harness registry.
func Builtins() *Registry {
	return builtinRegistry.clone()
}

// IsBuiltin reports whether name is a built-in harness plugin.
func IsBuiltin(name string) bool {
	return builtinRegistry.Has(name)
}

// Load returns the built-in plugins merged with user manifests from
// $home/harnesses/*.yaml (or .yml). A missing directory is ignored.
func Load(home string) (*Registry, error) {
	r := Builtins()
	if strings.TrimSpace(home) == "" {
		return r, nil
	}
	dir := filepath.Join(home, "harnesses")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		if e.IsDir() || !isYAML(e.Name()) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		var p Plugin
		if err := yaml.Unmarshal(b, &p); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := p.normalize(); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if p.Name == "claude" {
			return nil, fmt.Errorf(`%s: "claude" is built in. Choose another name for this harness`, path)
		}
		p.Builtin = false
		p.Source = "user"
		r.set(p)
	}
	return r, nil
}

// WithCommands returns a derived registry with legacy config.yaml custom
// commands applied. Custom commands cannot override "claude", matching config
// validation, and may still override "pi".
func (r *Registry) WithCommands(commands map[string][]string) *Registry {
	out := r.clone()
	names := make([]string, 0, len(commands))
	for name := range commands {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		argv := commands[name]
		if name == "claude" || len(argv) == 0 {
			continue
		}
		if existing, ok := out.plugins[name]; ok {
			// Overlay the command while keeping declared metadata (such as Pi's
			// models, shorthands, efforts, take_over, and free-model support).
			p := existing.clone()
			p.Kind = "command"
			p.Command = slices.Clone(argv)
			p.Permissions = "none"
			p.Resumes = false
			p.SupportsFree = existing.SupportsFree && name == "pi"
			p.Builtin = false
			p.Source = "config"
			out.set(p)
			continue
		}
		out.set(Plugin{
			Name:        name,
			Label:       name,
			Kind:        "command",
			Command:     slices.Clone(argv),
			Permissions: "none",
			Builtin:     false,
			Source:      "config",
		})
	}
	return out
}

func (r *Registry) clone() *Registry {
	out := &Registry{
		plugins: make(map[string]Plugin, len(r.plugins)),
		order:   slices.Clone(r.order),
	}
	for k, v := range r.plugins {
		out.plugins[k] = v.clone()
	}
	return out
}

func (r *Registry) set(p Plugin) {
	if _, exists := r.plugins[p.Name]; !exists {
		r.order = append(r.order, p.Name)
	}
	r.plugins[p.Name] = p
}

// Get looks up a harness plugin by name.
func (r *Registry) Get(name string) (Plugin, bool) {
	p, ok := r.plugins[name]
	if !ok {
		return Plugin{}, false
	}
	return p.clone(), true
}

// Has reports whether a harness plugin is registered.
func (r *Registry) Has(name string) bool {
	_, ok := r.plugins[name]
	return ok
}

// Plugins returns all registered plugins in stable order.
func (r *Registry) Plugins() []Plugin {
	out := make([]Plugin, 0, len(r.order))
	for _, name := range r.order {
		if p, ok := r.plugins[name]; ok {
			out = append(out, p.clone())
		}
	}
	return out
}

// TakeOver returns the argv to continue a recorded session in a terminal, or
// nil when the harness cannot resume in a terminal.
func (r *Registry) TakeOver(name, session string) []string {
	p, ok := r.plugins[name]
	if !ok || len(p.TakeOver) == 0 {
		return nil
	}
	argv := make([]string, len(p.TakeOver))
	for i, a := range p.TakeOver {
		argv[i] = strings.ReplaceAll(a, "{{session}}", session)
	}
	return argv
}

// Resolve builds an executable Harness from a registered Plugin.
func (r *Registry) Resolve(p Plugin, opts ResolveOptions) (Harness, error) {
	find := opts.Find
	switch p.Kind {
	case "claude":
		bin := p.Executable()
		if bin == "" {
			bin = "claude"
		}
		if find != nil {
			var err error
			bin, err = find(bin, p.Missing)
			if err != nil {
				return nil, err
			}
		}
		return Claude{Bin: bin, Hooks: opts.ClaudeHooks, OnRateLimit: opts.OnRateLimit}, nil
	case "pi":
		bin := p.Executable()
		if bin == "" {
			bin = "pi"
		}
		if find != nil {
			var err error
			bin, err = find(bin, p.Missing)
			if err != nil {
				return nil, err
			}
		}
		return Pi{Bin: bin, Models: opts.PiModels, FreeModels: opts.FreeModels}, nil
	case "command", "":
		if len(p.Command) == 0 {
			return nil, fmt.Errorf("The harness %q needs a command", p.Name)
		}
		if p.Name == "pi" {
			return PiCommand{Argv: slices.Clone(p.Command)}, nil
		}
		return Command{Argv: slices.Clone(p.Command)}, nil
	default:
		return nil, fmt.Errorf("There is no support for harness kind %q", p.Kind)
	}
}
