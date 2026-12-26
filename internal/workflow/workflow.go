// Package workflow defines the YAML workflow format: parsing, validation and templating.
package workflow

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Authoring is the guide to the format, for people and for agents that write workflows.
//
//go:embed authoring.md
var Authoring string

const (
	TypeAgent   = "agent"
	TypeShell   = "shell"
	TypeHandoff = "handoff"
	TypeForeach = "foreach"

	WorkspaceNew     = "new"
	WorkspaceRepo    = "repo"
	WorkspaceScratch = "scratch"

	DefaultMaxLoops       = 3
	DefaultTimeoutMinutes = 60
)

type Workflow struct {
	Name        string        `yaml:"name" json:"name"`
	Description string        `yaml:"description" json:"description"`
	Category    string        `yaml:"category" json:"category,omitempty"`
	Tags        []string      `yaml:"tags" json:"tags"`
	Inputs      []Field       `yaml:"inputs" json:"inputs"`
	Workspace   string        `yaml:"workspace" json:"workspace"`
	Defaults    AgentSettings `yaml:"defaults" json:"defaults"`
	// Context lists files whose text every agent step is given. See LoadContext.
	Context []string `yaml:"context" json:"context,omitempty"`
	// Scaffold names a template directory copied into the workspace at run start.
	Scaffold string `yaml:"scaffold,omitempty" json:"scaffold,omitempty"`
	Steps    []Step `yaml:"steps" json:"steps"`
}

// Field is a form field, used for both workflow inputs and handoff forms.
type Field struct {
	ID          string   `yaml:"id" json:"id"`
	Label       string   `yaml:"label" json:"label"`
	Help        string   `yaml:"help" json:"help,omitempty"`
	Type        string   `yaml:"type" json:"type"`
	Options     []string `yaml:"options" json:"options,omitempty"`
	Default     string   `yaml:"default" json:"default,omitempty"`
	Placeholder string   `yaml:"placeholder" json:"placeholder,omitempty"`
	Required    bool     `yaml:"required" json:"required,omitempty"`
}

type AgentSettings struct {
	Harness        string  `yaml:"harness" json:"harness,omitempty"`
	Model          string  `yaml:"model" json:"model,omitempty"`
	Effort         string  `yaml:"effort" json:"effort,omitempty"`
	Permissions    string  `yaml:"permissions" json:"permissions,omitempty"`
	TimeoutMinutes int     `yaml:"timeout_minutes" json:"timeout_minutes,omitempty"`
	BudgetUSD      float64 `yaml:"budget_usd" json:"budget_usd,omitempty"`
	// Integrations loads the user's own MCP servers and skills.
	Integrations bool `yaml:"integrations" json:"integrations,omitempty"`
	// Handover controls automatic handover injection from preceding steps:
	// "auto" (default) or "none".
	Handover string `yaml:"handover,omitempty" json:"handover,omitempty"`
	// ContextBudget is the target ceiling in estimated tokens for starting
	// context. Zero means unset.
	ContextBudget int `yaml:"context_budget,omitempty" json:"context_budget,omitempty"`
	// BudgetAction controls what happens when starting context exceeds
	// ContextBudget: "warn" (default when ContextBudget > 0) or "fail".
	BudgetAction string `yaml:"budget_action,omitempty" json:"budget_action,omitempty"`
}

type Step struct {
	ID   string `yaml:"id" json:"id"`
	Name string `yaml:"name" json:"name"`
	Type string `yaml:"type" json:"type"`
	// Needs is nil when omitted, which means "after the step above".
	// Parse resolves it, so after parsing it is always explicit.
	Needs []string `yaml:"needs" json:"needs"`
	When  string   `yaml:"when" json:"when,omitempty"`

	// Agent
	AgentSettings `yaml:",inline"`
	Prompt        string   `yaml:"prompt" json:"prompt,omitempty"`
	Contract      string   `yaml:"contract,omitempty" json:"contract,omitempty"`
	Session       string   `yaml:"session" json:"session,omitempty"`
	Produces      []string `yaml:"produces" json:"produces,omitempty"`
	Verdict       bool     `yaml:"verdict" json:"verdict,omitempty"`
	CheckFile     string   `yaml:"check_file,omitempty" json:"check_file,omitempty"`
	// Context is nil when omitted, which means inherit the workflow's context.
	// An empty list means no context files, so both must survive in JSON.
	Context   []string `yaml:"context,omitempty" json:"context"`
	DoNotLoad []string `yaml:"do_not_load,omitempty" json:"do_not_load,omitempty"`

	// Shell
	Run string `yaml:"run" json:"run,omitempty"`

	// Agent with a verdict, or shell
	OnFail *OnFail `yaml:"on_fail" json:"on_fail,omitempty"`

	// Handoff
	Message string `yaml:"message" json:"message,omitempty"`
	// Show is nil when omitted, which means "files produced by the steps it
	// follows". An empty list means none, so both must survive in JSON.
	Show   []string `yaml:"show" json:"show"`
	Fields []Field  `yaml:"fields" json:"fields,omitempty"`
	Revise string   `yaml:"revise" json:"revise,omitempty"`

	// Foreach
	Items    string            `yaml:"items" json:"items,omitempty"`
	Workflow string            `yaml:"workflow" json:"workflow,omitempty"`
	With     map[string]string `yaml:"with" json:"with,omitempty"`
	Title    string            `yaml:"title" json:"title,omitempty"`
	Parallel bool              `yaml:"parallel" json:"parallel,omitempty"`
}

type OnFail struct {
	Retry string `yaml:"retry" json:"retry"`
	Max   int    `yaml:"max" json:"max,omitempty"`
}

// Issue is a validation problem. Step is empty for workflow-level problems.
type Issue struct {
	Step    string `json:"step,omitempty"`
	Message string `json:"message"`
}

func (i Issue) String() string {
	if i.Step != "" {
		return fmt.Sprintf("step %q: %s", i.Step, i.Message)
	}
	return i.Message
}

// Parse reads a workflow and returns it with every problem found. The workflow
// is nil only when the YAML itself cannot be read.
func Parse(src []byte) (*Workflow, []Issue) {
	var w Workflow
	dec := yaml.NewDecoder(bytes.NewReader(src))
	dec.KnownFields(true)
	if err := dec.Decode(&w); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, []Issue{{Message: "The file is empty"}}
		}
		var te *yaml.TypeError
		if errors.As(err, &te) {
			var issues []Issue
			for _, m := range te.Errors {
				issues = append(issues, Issue{Message: friendlyYAML(m)})
			}
			return nil, issues
		}
		return nil, []Issue{{Message: strings.TrimPrefix(err.Error(), "yaml: ")}}
	}
	w.normalise()
	return &w, w.validate()
}

var (
	unknownField = regexp.MustCompile(`^line (\d+): field (\S+) not found in type \S+$`)
	badType      = regexp.MustCompile("^line (\\d+): cannot unmarshal \\S+( `.*`)? into (.+)$")
)

func friendlyYAML(m string) string {
	if p := unknownField.FindStringSubmatch(m); p != nil {
		return fmt.Sprintf("Line %s: unknown setting %q", p[1], p[2])
	}
	if p := badType.FindStringSubmatch(m); p != nil {
		want := "a different kind of value"
		switch {
		case strings.HasPrefix(p[3], "[]"):
			want = "a list"
		case p[3] == "int" || p[3] == "float64":
			want = "a number"
		case p[3] == "bool":
			want = "true or false"
		case p[3] == "string":
			want = "text"
		}
		return fmt.Sprintf("Line %s: expected %s here%s", p[1], want, p[2])
	}
	return m
}

func (w *Workflow) normalise() {
	if w.Workspace == "" {
		w.Workspace = WorkspaceScratch
	}
	normaliseFields(w.Inputs)
	for i := range w.Steps {
		s := &w.Steps[i]
		if s.Name == "" {
			s.Name = humanise(s.ID)
		}
		if s.Needs == nil {
			s.Needs = []string{}
			if i > 0 {
				s.Needs = []string{w.Steps[i-1].ID}
			}
		}
		if s.OnFail != nil && s.OnFail.Max == 0 {
			s.OnFail.Max = DefaultMaxLoops
		}
		normaliseFields(s.Fields)
	}
}

func normaliseFields(fs []Field) {
	for i := range fs {
		if fs[i].Type == "" {
			fs[i].Type = "string"
		}
		if fs[i].Label == "" {
			fs[i].Label = humanise(fs[i].ID)
		}
	}
}

func humanise(id string) string {
	s := strings.NewReplacer("-", " ", "_", " ").Replace(id)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (w *Workflow) Step(id string) *Step {
	for i := range w.Steps {
		if w.Steps[i].ID == id {
			return &w.Steps[i]
		}
	}
	return nil
}

// Settings returns the step's agent settings with workflow defaults applied.
func (w *Workflow) Settings(s *Step) AgentSettings {
	a, d := s.AgentSettings, w.Defaults
	if a.Harness == "" {
		a.Harness = d.Harness
	}
	if a.Model == "" {
		a.Model = d.Model
	}
	if a.Effort == "" {
		a.Effort = d.Effort
	}
	if a.Permissions == "" {
		a.Permissions = d.Permissions
	}
	if a.Permissions == "" {
		a.Permissions = "auto"
	}
	if a.TimeoutMinutes == 0 {
		a.TimeoutMinutes = d.TimeoutMinutes
	}
	if a.TimeoutMinutes == 0 {
		a.TimeoutMinutes = DefaultTimeoutMinutes
	}
	if a.BudgetUSD == 0 {
		a.BudgetUSD = d.BudgetUSD
	}
	a.Integrations = a.Integrations || d.Integrations
	if a.Handover == "" {
		a.Handover = d.Handover
	}
	if a.Handover == "" {
		a.Handover = "auto"
	}
	if a.ContextBudget == 0 {
		a.ContextBudget = d.ContextBudget
	}
	if a.BudgetAction == "" {
		a.BudgetAction = d.BudgetAction
	}
	if a.ContextBudget > 0 && a.BudgetAction == "" {
		a.BudgetAction = "warn"
	}
	return a
}

// Ancestors returns every step that must finish before id.
func (w *Workflow) Ancestors(id string) map[string]bool {
	seen := map[string]bool{}
	var walk func(string)
	walk = func(id string) {
		s := w.Step(id)
		if s == nil {
			return
		}
		for _, n := range s.Needs {
			if !seen[n] {
				seen[n] = true
				walk(n)
			}
		}
	}
	walk(id)
	return seen
}

// Descendants returns every step that runs after id, in workflow order.
func (w *Workflow) Descendants(id string) []string {
	var out []string
	for _, s := range w.Steps {
		if s.ID != id && w.Ancestors(s.ID)[id] {
			out = append(out, s.ID)
		}
	}
	return out
}

var (
	idPattern     = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	fieldTypes    = []string{"string", "text", "select", "boolean", "number"}
	permissions   = []string{"", "read", "edit", "auto", "full"}
	efforts       = []string{"", "low", "medium", "high", "xhigh", "max"}
	handovers     = []string{"", "auto", "none"}
	budgetActions = []string{"", "warn", "fail"}
	categories    = []string{"wellness", "gaming", "programming", "work", "life advice", "brainstorming", "problem solving"}
)

func oneOf(v string, options []string) bool {
	for _, o := range options {
		if v == o {
			return true
		}
	}
	return false
}

func (w *Workflow) validate() []Issue {
	var issues []Issue
	add := func(step, format string, args ...any) {
		issues = append(issues, Issue{Step: step, Message: fmt.Sprintf(format, args...)})
	}

	if w.Name == "" {
		add("", "The workflow needs a name")
	}
	if !oneOf(w.Workspace, []string{WorkspaceNew, WorkspaceRepo, WorkspaceScratch}) {
		add("", "workspace must be new, repo or scratch, not %q", w.Workspace)
	}
	if w.Category != "" && !oneOf(w.Category, categories) {
		add("", "category must be one of %s, not %q", strings.Join(categories, ", "), w.Category)
	}
	if len(w.Steps) == 0 {
		add("", "Add at least one step")
	}
	for _, m := range fieldIssues(w.Inputs, "Input") {
		add("", "%s", m)
	}
	for _, m := range settingIssues(w.Defaults) {
		add("", "defaults: %s", m)
	}
	for _, p := range w.Context {
		if !IsFactoryPath(p) {
			add("", "context: %q must be a full path or start with ~/", p)
		}
	}
	if w.Scaffold != "" && !IsFactoryPath(w.Scaffold) {
		if err := ValidateWorkingPath(w.Scaffold); err != nil {
			add("", "scaffold: %q %s", w.Scaffold, err)
		}
	}

	seen := map[string]bool{}
	for i, s := range w.Steps {
		if !idPattern.MatchString(s.ID) {
			add(s.ID, "Step %d needs an id made of lowercase letters, numbers, - or _", i+1)
		} else if seen[s.ID] {
			add(s.ID, "Two steps share the id %q", s.ID)
		}
		seen[s.ID] = true
	}

	for _, s := range w.Steps {
		for _, n := range s.Needs {
			if n == s.ID {
				add(s.ID, "A step cannot follow itself")
			} else if w.Step(n) == nil {
				add(s.ID, "Follows %q, which does not exist", n)
			}
		}
	}
	// Reference checks below walk the graph, so stop here if it is not a DAG.
	for _, s := range w.Steps {
		if w.Ancestors(s.ID)[s.ID] {
			add(s.ID, "Steps wait for each other in a circle")
		}
	}
	if len(issues) > 0 {
		return issues
	}

	exported := map[string]string{}
	checkExport := func(step, name, declaration string) {
		if prior, ok := exported[name]; ok {
			add(step, "%s and %s both export %s", prior, declaration, name)
		} else {
			exported[name] = declaration
		}
	}
	for _, f := range w.Inputs {
		checkExport("", inputEnv(f.ID), fmt.Sprintf("input %q", f.ID))
	}
	for i := range w.Steps {
		s := &w.Steps[i]
		w.validateStep(s, add)
		checkExport(s.ID, outputEnv(s.ID), fmt.Sprintf("output of step %q", s.ID))
		for _, f := range s.Fields {
			checkExport(s.ID, fieldEnv(s.ID, f.ID), fmt.Sprintf("field %q of step %q", f.ID, s.ID))
		}
	}
	return issues
}

func (w *Workflow) validateStep(s *Step, add func(step, format string, args ...any)) {
	before := w.Ancestors(s.ID)
	earlierAgent := func(key, id string) {
		t := w.Step(id)
		if t == nil || !before[id] || t.Type != TypeAgent {
			add(s.ID, "%s must name an earlier agent step, not %q", key, id)
		}
	}
	notFor := func(set bool, key string) {
		if set {
			add(s.ID, "%s does not apply to a %s step", key, s.Type)
		}
	}

	switch s.Type {
	case TypeAgent:
		if strings.TrimSpace(s.Prompt) == "" && strings.TrimSpace(s.Contract) == "" {
			add(s.ID, "Write a prompt or set contract for the agent")
		}
		if s.Prompt != "" && s.Contract != "" {
			add(s.ID, "prompt and contract cannot both be set")
		}
		if s.Contract != "" {
			if err := ValidateWorkingPath(s.Contract); err != nil {
				add(s.ID, "contract: %q %s", s.Contract, err)
			}
		}
		if s.Verdict && s.CheckFile != "" {
			add(s.ID, "verdict and check_file cannot both be set")
		}
		if s.CheckFile != "" {
			if err := ValidateWorkingPath(s.CheckFile); err != nil {
				add(s.ID, "check_file: %q %s", s.CheckFile, err)
			}
		}
		for _, m := range settingIssues(s.AgentSettings) {
			add(s.ID, "%s", m)
		}
		if s.Session != "" {
			earlierAgent("session", s.Session)
		}
		if s.OnFail != nil && !s.Verdict && s.CheckFile == "" {
			add(s.ID, "on_fail on an agent step needs verdict: true or check_file")
		}
		for _, p := range s.Produces {
			if !localPath(p) {
				add(s.ID, "produces: %q must be a path inside the workspace", p)
			}
		}
		for _, p := range s.Context {
			if !IsFactoryPath(p) {
				if err := ValidateWorkingPath(p); err != nil {
					add(s.ID, "context: %q %s", p, err)
				}
			}
		}
	case TypeShell:
		if strings.TrimSpace(s.Run) == "" {
			add(s.ID, "Write a command to run")
		}
		if strings.Contains(s.Run, "{{") && len(references(s.Run)) > 0 {
			add(s.ID, "Shell steps cannot use {{...}}. Use environment variables such as \"$INPUT_NAME\" or \"$STEP_NAME_OUTPUT\"")
		}
		if s.CheckFile != "" {
			if err := ValidateWorkingPath(s.CheckFile); err != nil {
				add(s.ID, "check_file: %q %s", s.CheckFile, err)
			}
		}
	case TypeHandoff:
		if s.Revise != "" {
			earlierAgent("revise", s.Revise)
		}
		for _, m := range fieldIssues(s.Fields, "Field") {
			add(s.ID, "%s", m)
		}
		for _, p := range s.Show {
			if !localPath(p) {
				add(s.ID, "show: %q must be a path inside the workspace", p)
			}
		}
	case TypeForeach:
		if strings.TrimSpace(s.Items) == "" {
			add(s.ID, "Set items to a list or reference to loop over")
		}
		if strings.TrimSpace(s.Workflow) == "" {
			add(s.ID, "Choose a workflow to trigger for each item")
		}
	default:
		add(s.ID, "type must be agent, shell, handoff or foreach, not %q", s.Type)
		return
	}

	if s.Type != TypeAgent {
		notFor(s.Prompt != "", "prompt")
		notFor(s.Contract != "", "contract")
		notFor(s.Session != "", "session")
		notFor(len(s.Produces) > 0, "produces")
		notFor(s.Verdict, "verdict")
		notFor(s.Context != nil, "context")
		notFor(len(s.DoNotLoad) > 0, "do_not_load")
		if s.Type != TypeShell {
			notFor(s.CheckFile != "", "check_file")
		}
		a := s.AgentSettings
		if s.Type == TypeShell {
			a.TimeoutMinutes = 0
		}
		notFor(a != AgentSettings{}, "harness, model, effort, permissions, timeout_minutes, budget_usd, handover or integrations")
	}
	if s.Type != TypeShell {
		notFor(s.Run != "", "run")
	}
	if s.Type != TypeHandoff {
		notFor(s.Message != "", "message")
		notFor(len(s.Show) > 0, "show")
		notFor(len(s.Fields) > 0, "fields")
		notFor(s.Revise != "", "revise")
	} else {
		notFor(s.OnFail != nil, "on_fail")
	}
	if s.Type != TypeForeach {
		notFor(s.Items != "", "items")
		notFor(s.Workflow != "", "workflow")
		notFor(len(s.With) > 0, "with")
		notFor(s.Title != "", "title")
		notFor(s.Parallel, "parallel")
	} else {
		notFor(s.OnFail != nil, "on_fail")
	}

	if s.OnFail != nil {
		earlierAgent("on_fail.retry", s.OnFail.Retry)
		if s.OnFail.Max < 1 {
			add(s.ID, "on_fail.max must be at least 1")
		}
	}

	if s.When != "" {
		c, err := parseCondition(s.When)
		if err != nil {
			add(s.ID, "when: %s", err)
		} else if m := w.checkRef(c.ref, before); m != "" {
			add(s.ID, "when: %s", m)
		}
	}
	for _, text := range []string{s.Prompt, s.Message, s.Items} {
		for _, r := range references(text) {
			if m := w.checkRef(r, before); m != "" {
				add(s.ID, "%s", m)
			}
		}
	}
	if s.Type == TypeForeach {
		for _, r := range references(s.Title) {
			if m := w.checkRefWith(r, before, true); m != "" {
				add(s.ID, "title: %s", m)
			}
		}
		for k, v := range s.With {
			for _, r := range references(v) {
				if m := w.checkRefWith(r, before, true); m != "" {
					add(s.ID, "with.%s: %s", k, m)
				}
			}
		}
	}
}

func localPath(p string) bool { return filepath.IsLocal(p) }

func settingIssues(a AgentSettings) []string {
	var out []string
	if !oneOf(a.Permissions, permissions) {
		out = append(out, fmt.Sprintf("permissions must be read, edit, auto or full, not %q", a.Permissions))
	}
	if !oneOf(a.Effort, efforts) {
		out = append(out, fmt.Sprintf("effort must be low, medium, high, xhigh or max, not %q", a.Effort))
	}
	if !oneOf(a.Handover, handovers) {
		out = append(out, fmt.Sprintf("handover must be auto or none, not %q", a.Handover))
	}
	if !oneOf(a.BudgetAction, budgetActions) {
		out = append(out, fmt.Sprintf("budget_action must be warn or fail, not %q", a.BudgetAction))
	}
	if a.ContextBudget < 0 {
		out = append(out, "context_budget cannot be negative")
	}
	if a.TimeoutMinutes < 0 || a.BudgetUSD < 0 {
		out = append(out, "timeout_minutes and budget_usd cannot be negative")
	}
	return out
}

func fieldIssues(fs []Field, noun string) []string {
	var out []string
	seen := map[string]bool{}
	for i, f := range fs {
		if !idPattern.MatchString(f.ID) {
			out = append(out, fmt.Sprintf("%s %d needs an id made of lowercase letters, numbers, - or _", noun, i+1))
			continue
		}
		if seen[f.ID] {
			out = append(out, fmt.Sprintf("%s id %q is used twice", noun, f.ID))
		}
		seen[f.ID] = true
		if !oneOf(f.Type, fieldTypes) {
			out = append(out, fmt.Sprintf("%s %q: type must be string, text, select, boolean or number", noun, f.ID))
		}
		if f.Type == "select" && len(f.Options) == 0 {
			out = append(out, fmt.Sprintf("%s %q needs options", noun, f.ID))
		}
		if f.Type == "select" && f.Default != "" && !oneOf(f.Default, f.Options) {
			out = append(out, fmt.Sprintf("%s %q: the default is not one of the options", noun, f.ID))
		}
	}
	return out
}

// CheckValues applies defaults and reports missing or invalid form values.
func CheckValues(fs []Field, in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range fs {
		v, ok := in[f.ID]
		if !ok {
			v = f.Default
		}
		if f.Type == "boolean" && v == "" {
			v = "false"
		}
		if f.Required && strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("%s is required", f.Label)
		}
		if f.Type == "select" && v != "" && !oneOf(v, f.Options) {
			return nil, fmt.Errorf("%s: %q is not one of the options", f.Label, v)
		}
		out[f.ID] = v
	}
	return out, nil
}
