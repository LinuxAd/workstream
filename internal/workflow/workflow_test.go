package workflow

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const valid = `
name: Demo
inputs:
  - id: idea
    required: true
  - id: kind
    type: select
    options: [api, cli]
    default: api
workspace: new
defaults: { model: sonnet }
steps:
  - id: plan
    type: agent
    prompt: "Plan {{inputs.idea}}"
    produces: [docs/plan.md]
  - id: ok
    type: handoff
    revise: plan
    fields: [{ id: name }]
  - id: build
    type: agent
    model: opus
    session: plan
    prompt: "Call it {{ steps.ok.fields.name }}. Ignore {{ .Values.other }}"
  - id: test
    type: shell
    run: make test
    on_fail: { retry: build }
  - id: lint
    type: shell
    needs: [build]
    when: inputs.kind == api
    run: make lint
`

func TestParseResolvesDefaults(t *testing.T) {
	w, issues := Parse([]byte(valid))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	if got := w.Step("ok").Needs; !reflect.DeepEqual(got, []string{"plan"}) {
		t.Errorf("implicit needs = %v", got)
	}
	if got := w.Step("plan").Needs; got == nil || len(got) != 0 {
		t.Errorf("first step needs = %v", got)
	}
	if w.Step("test").OnFail.Max != DefaultMaxLoops {
		t.Error("on_fail.max default not applied")
	}
	if s := w.Settings(w.Step("plan")); s.Model != "sonnet" || s.Permissions != "auto" || s.TimeoutMinutes != 60 {
		t.Errorf("settings = %+v", s)
	}
	if s := w.Settings(w.Step("build")); s.Model != "opus" {
		t.Errorf("step model should win, got %q", s.Model)
	}
	if got := w.Descendants("build"); !reflect.DeepEqual(got, []string{"test", "lint"}) {
		t.Errorf("descendants = %v", got)
	}
}

func TestParseCategory(t *testing.T) {
	for _, category := range []string{"", "wellness", "gaming", "programming", "work", "life advice", "brainstorming", "problem solving"} {
		t.Run(category, func(t *testing.T) {
			src := "name: Demo\n"
			if category != "" {
				src += "category: " + category + "\n"
			}
			src += "steps: [{id: a, type: shell, run: ls}]\n"
			w, issues := Parse([]byte(src))
			if len(issues) > 0 {
				t.Fatal(issues)
			}
			if w.Category != category {
				t.Errorf("category = %q, want %q", w.Category, category)
			}
		})
	}
	for _, category := range []string{"Programming", "life_advice", "other", " programming"} {
		t.Run("invalid "+category, func(t *testing.T) {
			src := "name: Demo\ncategory: '" + category + "'\nsteps: [{id: a, type: shell, run: ls}]\n"
			_, issues := Parse([]byte(src))
			if len(issues) != 1 || !strings.Contains(issues[0].Message, "category must be one of") {
				t.Errorf("issues = %v", issues)
			}
		})
	}
}

func TestValidationMessages(t *testing.T) {
	step := func(s string) string { return "name: X\ninputs: [{id: a}]\nsteps:\n" + s }
	cases := map[string]struct{ src, want string }{
		"empty":              {"", "empty"},
		"unknown key":        {"name: X\nstepz: []", `unknown setting "stepz"`},
		"wrong type":         {"name: X\nsteps: nope", "expected a list"},
		"no name":            {"steps: [{id: a, type: shell, run: ls}]", "needs a name"},
		"bad id":             {step("- {id: A B, type: shell, run: ls}"), "needs an id"},
		"duplicate":          {step("- {id: a, type: shell, run: ls}\n- {id: a, type: shell, run: ls}"), "share the id"},
		"cycle":              {step("- {id: a, type: shell, run: ls, needs: [b]}\n- {id: b, type: shell, run: ls}"), "circle"},
		"missing need":       {step("- {id: a, type: shell, run: ls, needs: [zz]}"), "does not exist"},
		"unknown input":      {step("- {id: a, type: agent, prompt: 'hi {{inputs.b}}'}"), `no input called "b"`},
		"later reference":    {step("- {id: a, type: agent, prompt: '{{steps.b.output}}'}\n- {id: b, type: shell, run: ls}"), "has not run"},
		"shell template":     {step("- {id: a, type: shell, run: 'echo {{inputs.a}}'}"), "environment variables"},
		"revise forward":     {step("- {id: a, type: handoff, revise: b}\n- {id: b, type: agent, prompt: x}"), "earlier agent"},
		"on_fail no judge":   {step("- {id: a, type: agent, prompt: x}\n- {id: b, type: agent, prompt: x, on_fail: {retry: a}}"), "verdict: true"},
		"misplaced key":      {step("- {id: a, type: shell, run: ls, prompt: x}"), "prompt does not apply"},
		"escape":             {step("- {id: a, type: agent, prompt: x, produces: [../x]}"), "inside the workspace"},
		"bad when":           {step("- {id: a, type: shell, run: ls, when: 'inputs.a > 3'}"), "cannot read"},
		"shell integrations": {step("- {id: a, type: shell, run: ls, integrations: true}"), "integrations does not apply"},
		"permissions":        {step("- {id: a, type: agent, prompt: x, permissions: yolo}"), "permissions must be"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, issues := Parse([]byte(c.src))
			for _, i := range issues {
				if strings.Contains(i.String(), c.want) {
					return
				}
			}
			t.Errorf("want an issue containing %q, got %v", c.want, issues)
		})
	}
}

func TestRenderAndConditions(t *testing.T) {
	v := Values{
		Inputs:  map[string]string{"a": "{{inputs.b}}", "b": "no", "yes": "true", "off": "false"},
		Outputs: map[string]string{"s-1": "out"},
		Fields:  map[string]map[string]string{"h": {"f": "val"}},
	}
	if got := v.Render("{{inputs.a}} {{ steps.s-1.output }} {{steps.h.fields.f}} {{ .Other }}"); got != "{{inputs.b}} out val {{ .Other }}" {
		t.Errorf("render = %q", got)
	}
	for when, want := range map[string]bool{
		"": true, "inputs.yes": true, "inputs.off": false, "inputs.b == no": true,
		"inputs.b != 'no'": false, `steps.h.fields.f == "val"`: true,
	} {
		if v.Test(when) != want {
			t.Errorf("Test(%q) != %v", when, want)
		}
	}
	env := strings.Join(v.Env(), "\n")
	for _, want := range []string{"INPUT_B=no", "STEP_S_1_OUTPUT=out", "STEP_H_FIELD_F=val"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
}

func TestCheckValues(t *testing.T) {
	fs := []Field{{ID: "a", Label: "A", Type: "string", Required: true}, {ID: "b", Type: "boolean"}, {ID: "c", Label: "C", Type: "select", Options: []string{"x"}, Default: "x"}}
	if _, err := CheckValues(fs, map[string]string{"a": " "}); err == nil {
		t.Error("blank required value accepted")
	}
	if _, err := CheckValues(fs, map[string]string{"a": "1", "c": "z"}); err == nil {
		t.Error("unknown option accepted")
	}
	got, err := CheckValues(fs, map[string]string{"a": "1"})
	if err != nil || got["b"] != "false" || got["c"] != "x" {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestAuthoringExampleIsValid(t *testing.T) {
	_, rest, _ := strings.Cut(Authoring, "```yaml\n")
	src, _, _ := strings.Cut(rest, "```")
	if _, issues := Parse([]byte(src)); len(issues) > 0 {
		t.Error(issues)
	}
}

func TestForeachValidation(t *testing.T) {
	ok := `
name: Loop
inputs: [{id: items}]
steps:
  - id: plan
    type: agent
    prompt: List tasks
  - id: each
    type: foreach
    items: "{{steps.plan.output}}"
    workflow: local/child
    title: "Task {{index}}: {{item}}"
    parallel: true
    with:
      task: "{{item}}"
      extra: "{{inputs.items}}"
`
	if _, issues := Parse([]byte(ok)); len(issues) > 0 {
		t.Fatalf("unexpected issues: %v", issues)
	}
	cases := map[string]struct{ src, want string }{
		"missing items":    {"name: X\nsteps: [{id: a, type: foreach, workflow: s/w}]", "Set items"},
		"missing workflow": {"name: X\nsteps: [{id: a, type: foreach, items: '[\"x\"]'}]", "Choose a workflow"},
		"item in agent":    {"name: X\nsteps: [{id: a, type: agent, prompt: '{{item}}'}]", "only be used inside a foreach"},
		"item in items":    {"name: X\nsteps: [{id: a, type: foreach, items: '{{item}}', workflow: s/w}]", "only be used inside a foreach"},
		"agent with":       {"name: X\nsteps: [{id: a, type: agent, prompt: hi, with: {k: v}}]", "with does not apply to a agent"},
		"bad with ref":     {"name: X\nsteps: [{id: a, type: foreach, items: 'x', workflow: s/w, with: {k: '{{inputs.nope}}'}}]", "no input called"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, issues := Parse([]byte(c.src))
			for _, i := range issues {
				if strings.Contains(i.String(), c.want) {
					return
				}
			}
			t.Errorf("want an issue containing %q, got %v", c.want, issues)
		})
	}
}

func TestParseItems(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"   \n  ", nil},
		{`["a", " b ", ""]`, []string{"a", "b"}},
		{`[{"id":1},{"id":2}]`, []string{`{"id":1}`, `{"id":2}`}},
		{"- first\n* second\n+ third\n4. fourth\nplain\n\n", []string{"first", "second", "third", "fourth", "plain"}},
	}
	for _, c := range cases {
		if got := ParseItems(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ParseItems(%q) = %#v, want %#v", c.in, got, c.want)
		}
	}
}

func TestSettingsIntegrations(t *testing.T) {
	cases := map[string]struct {
		defaults, step string
		want           bool
	}{
		"neither":  {"{}", "", false},
		"step":     {"{}", ", integrations: true", true},
		"defaults": {"{integrations: true}", "", true},
		"either":   {"{integrations: true}", ", integrations: false", true},
	}
	for name, c := range cases {
		w, issues := Parse([]byte("name: X\ndefaults: " + c.defaults + "\nsteps: [{id: a, type: agent, prompt: x" + c.step + "}]"))
		if len(issues) > 0 {
			t.Fatal(name, issues)
		}
		if got := w.Settings(w.Step("a")).Integrations; got != c.want {
			t.Errorf("%s: integrations = %v", name, got)
		}
	}
}

func TestStepContextAndHandoverValidation(t *testing.T) {
	// Default handover is "auto"; step overrides defaults.
	cases := map[string]struct {
		defaults, step string
		want           string
	}{
		"default":         {"{}", "", "auto"},
		"defaults none":   {"{handover: none}", "", "none"},
		"step overrides":  {"{handover: none}", ", handover: auto", "auto"},
		"step none":       {"{}", ", handover: none", "none"},
	}
	for name, c := range cases {
		w, issues := Parse([]byte("name: X\ndefaults: " + c.defaults + "\nsteps: [{id: a, type: agent, prompt: x" + c.step + "}]"))
		if len(issues) > 0 {
			t.Fatalf("%s: %v", name, issues)
		}
		if got := w.Settings(w.Step("a")).Handover; got != c.want {
			t.Errorf("%s: handover = %q, want %q", name, got, c.want)
		}
	}

	// JSON round-trip preserves nil vs [] for Step.Context.
	w, issues := Parse([]byte("name: X\nsteps:\n  - {id: a, type: agent, prompt: x}\n  - {id: b, type: agent, prompt: y, context: []}\n"))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	raw, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Workflow
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Step("a").Context != nil {
		t.Errorf("omitted context became non-nil after JSON round-trip: %#v", decoded.Step("a").Context)
	}
	if decoded.Step("b").Context == nil || len(decoded.Step("b").Context) != 0 {
		t.Errorf("empty context did not survive JSON round-trip: %#v", decoded.Step("b").Context)
	}

	// Invalid handover values are rejected.
	if _, issues := Parse([]byte("name: X\nsteps: [{id: a, type: agent, prompt: x, handover: manual}]")); len(issues) == 0 {
		t.Errorf("expected issue for invalid handover value")
	}
	// context and do_not_load are rejected on shell steps.
	if _, issues := Parse([]byte("name: X\nsteps: [{id: s, type: shell, run: true, context: []}]")); len(issues) == 0 {
		t.Errorf("expected issue for context on shell step")
	}
	if _, issues := Parse([]byte("name: X\nsteps: [{id: s, type: shell, run: true, do_not_load: [secret.md]}]")); len(issues) == 0 {
		t.Errorf("expected issue for do_not_load on shell step")
	}
}

func TestScaffoldContractAndCheckFileValidation(t *testing.T) {
	valid := []string{
		"name: X\nscaffold: templates/article\nsteps: [{id: a, type: agent, contract: stages/01/CONTEXT.md, check_file: stages/01/output/check.md}]",
		"name: X\nscaffold: ~/templates/article\nsteps: [{id: a, type: agent, prompt: work}, {id: b, type: agent, contract: stages/02/CONTEXT.md, check_file: stages/02/check.md, on_fail: {retry: a, max: 2}}]",
		"name: X\nscaffold: /tmp/article\nsteps: [{id: a, type: agent, prompt: work}, {id: s, type: shell, run: true, check_file: out/check.md, on_fail: {retry: a}}]",
	}
	for i, src := range valid {
		if _, issues := Parse([]byte(src)); len(issues) > 0 {
			t.Errorf("valid case %d unexpected issues: %v", i, issues)
		}
	}

	invalid := map[string]struct {
		src, want string
	}{
		"scaffold escape":        {"name: X\nscaffold: ../outside\nsteps: [{id: a, type: agent, prompt: x}]", "scaffold:"},
		"scaffold git":           {"name: X\nscaffold: .git/hooks\nsteps: [{id: a, type: agent, prompt: x}]", ".git/"},
		"prompt and contract":    {"name: X\nsteps: [{id: a, type: agent, prompt: x, contract: CONTEXT.md}]", "cannot both be set"},
		"neither prompt nor con": {"name: X\nsteps: [{id: a, type: agent}]", "prompt or set contract"},
		"contract escape":        {"name: X\nsteps: [{id: a, type: agent, contract: ../CONTEXT.md}]", "contract:"},
		"contract abs":           {"name: X\nsteps: [{id: a, type: agent, contract: /tmp/CONTEXT.md}]", "contract:"},
		"contract git":           {"name: X\nsteps: [{id: a, type: agent, contract: .git/CONTEXT.md}]", ".git/"},
		"contract on shell":      {"name: X\nsteps: [{id: s, type: shell, run: true, contract: CONTEXT.md}]", "contract does not apply"},
		"verdict and check_file": {"name: X\nsteps: [{id: a, type: agent, prompt: x, verdict: true, check_file: check.md}]", "verdict and check_file"},
		"check_file escape":      {"name: X\nsteps: [{id: a, type: agent, prompt: x, check_file: ../check.md}]", "check_file:"},
		"check_file abs":         {"name: X\nsteps: [{id: s, type: shell, run: true, check_file: /tmp/check.md}]", "check_file:"},
		"check_file git":         {"name: X\nsteps: [{id: s, type: shell, run: true, check_file: .git/check.md}]", ".git/"},
		"check_file on handoff":  {"name: X\nsteps: [{id: h, type: handoff, check_file: check.md}]", "check_file does not apply"},
		"check_file on foreach":  {"name: X\nsteps: [{id: f, type: foreach, items: a, workflow: w, check_file: check.md}]", "check_file does not apply"},
	}
	for name, tc := range invalid {
		t.Run(name, func(t *testing.T) {
			_, issues := Parse([]byte(tc.src))
			for _, iss := range issues {
				if strings.Contains(iss.String(), tc.want) {
					return
				}
			}
			t.Errorf("want issue containing %q, got %v", tc.want, issues)
		})
	}
}

func TestContextBudgetAndActionValidation(t *testing.T) {
	cases := map[string]struct {
		defaults, step string
		wantBudget     int
		wantAction     string
	}{
		"unset":          {"{}", "", 0, ""},
		"defaults warn":  {"{context_budget: 8000}", "", 8000, "warn"},
		"defaults fail":  {"{context_budget: 4000, budget_action: fail}", "", 4000, "fail"},
		"step overrides": {"{context_budget: 8000, budget_action: fail}", ", context_budget: 2000, budget_action: warn", 2000, "warn"},
		"inherit action": {"{context_budget: 8000, budget_action: fail}", ", context_budget: 3000", 3000, "fail"},
	}
	for name, c := range cases {
		w, issues := Parse([]byte("name: X\ndefaults: " + c.defaults + "\nsteps: [{id: a, type: agent, prompt: x" + c.step + "}]"))
		if len(issues) > 0 {
			t.Fatalf("%s: %v", name, issues)
		}
		got := w.Settings(w.Step("a"))
		if got.ContextBudget != c.wantBudget || got.BudgetAction != c.wantAction {
			t.Errorf("%s: got (%d, %q), want (%d, %q)", name, got.ContextBudget, got.BudgetAction, c.wantBudget, c.wantAction)
		}
	}

	invalid := map[string]struct {
		src, want string
	}{
		"negative default budget": {"name: X\ndefaults: {context_budget: -1}\nsteps: [{id: a, type: agent, prompt: x}]", "context_budget cannot be negative"},
		"negative step budget":    {"name: X\nsteps: [{id: a, type: agent, prompt: x, context_budget: -10}]", "context_budget cannot be negative"},
		"bad default action":      {"name: X\ndefaults: {budget_action: block}\nsteps: [{id: a, type: agent, prompt: x}]", "budget_action must be warn or fail"},
		"bad step action":         {"name: X\nsteps: [{id: a, type: agent, prompt: x, budget_action: stop}]", "budget_action must be warn or fail"},
	}
	for name, tc := range invalid {
		t.Run(name, func(t *testing.T) {
			_, issues := Parse([]byte(tc.src))
			for _, iss := range issues {
				if strings.Contains(iss.String(), tc.want) {
					return
				}
			}
			t.Errorf("want issue containing %q, got %v", tc.want, issues)
		})
	}
}
