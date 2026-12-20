package workflow

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Values supplies the data that templates, conditions and shell steps read.
type Values struct {
	Workspace string
	Inputs    map[string]string
	Outputs   map[string]string            // step id -> output
	Fields    map[string]map[string]string // step id -> handoff form values
	Item      string                       // current item in a foreach step
	Index     string                       // 1-based item index in a foreach step
}

// Only text that looks like one of our references is treated as a template, so
// prompts can talk about other templating languages without escaping.
var refPattern = regexp.MustCompile(`\{\{\s*((?:inputs|steps)\.[A-Za-z0-9_.-]+|workspace|item|index)\s*\}\}`)

func references(text string) []string {
	var out []string
	for _, m := range refPattern.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func (w *Workflow) checkRef(ref string, before map[string]bool) string {
	return w.checkRefWith(ref, before, false)
}

func (w *Workflow) checkRefWith(ref string, before map[string]bool, allowItem bool) string {
	p := strings.Split(ref, ".")
	switch {
	case ref == "workspace":
		return ""
	case ref == "item" || ref == "index":
		if allowItem {
			return ""
		}
		return fmt.Sprintf("%s can only be used inside a foreach step's title or with values", ref)
	case p[0] == "inputs" && len(p) == 2:
		for _, f := range w.Inputs {
			if f.ID == p[1] {
				return ""
			}
		}
		return fmt.Sprintf("There is no input called %q", p[1])
	case p[0] == "steps" && len(p) >= 3:
		s := w.Step(p[1])
		if s == nil {
			return fmt.Sprintf("%s refers to a step that does not exist", ref)
		}
		if !before[p[1]] {
			return fmt.Sprintf("%s refers to a step that has not run by this point", ref)
		}
		if len(p) == 3 && p[2] == "output" {
			return ""
		}
		if len(p) == 4 && p[2] == "fields" {
			for _, f := range s.Fields {
				if f.ID == p[3] {
					return ""
				}
			}
			return fmt.Sprintf("Step %q has no field called %q", p[1], p[3])
		}
	}
	return fmt.Sprintf("%q is not something a step can refer to. Use inputs.x, steps.x.output or steps.x.fields.y", ref)
}

func (v Values) lookup(ref string) string {
	p := strings.Split(ref, ".")
	switch {
	case ref == "workspace":
		return v.Workspace
	case ref == "item":
		return v.Item
	case ref == "index":
		return v.Index
	case p[0] == "inputs":
		return v.Inputs[p[1]]
	case len(p) == 3:
		return v.Outputs[p[1]]
	default:
		return v.Fields[p[1]][p[3]]
	}
}

var listMarker = regexp.MustCompile(`^(?:[-*+]\s+|\d+[.)]\s+)`)

// ParseItems splits a rendered foreach items string into individual items.
// It accepts a JSON array, or a plain/bulleted newline-separated list.
func ParseItems(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "[") {
		var arr []json.RawMessage
		if err := json.Unmarshal([]byte(s), &arr); err == nil {
			out := make([]string, 0, len(arr))
			for _, elem := range arr {
				var str string
				var val string
				if err := json.Unmarshal(elem, &str); err == nil {
					val = strings.TrimSpace(str)
				} else {
					val = strings.TrimSpace(string(elem))
				}
				if val != "" {
					out = append(out, val)
				}
			}
			return out
		}
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		line = strings.TrimSpace(listMarker.ReplaceAllString(line, ""))
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// Render fills in references. Substituted text is not rendered again.
func (v Values) Render(text string) string {
	return refPattern.ReplaceAllStringFunc(text, func(m string) string {
		return v.lookup(refPattern.FindStringSubmatch(m)[1])
	})
}

type condition struct {
	ref, op, value string
}

var conditionPattern = regexp.MustCompile(`^\s*([A-Za-z0-9_.-]+?)\s*(?:(==|!=)\s*(.*?))?\s*$`)

func parseCondition(s string) (condition, error) {
	m := conditionPattern.FindStringSubmatch(s)
	if m == nil {
		return condition{}, fmt.Errorf("cannot read %q. Write inputs.x, or inputs.x == value", s)
	}
	return condition{m[1], m[2], strings.Trim(m[3], `"'`)}, nil
}

// Test evaluates a validated condition. An empty condition is true.
func (v Values) Test(when string) bool {
	if when == "" {
		return true
	}
	c, err := parseCondition(when)
	if err != nil {
		panic(err) // unreachable: workflows are validated before they run
	}
	got := v.lookup(c.ref)
	switch c.op {
	case "==":
		return got == c.value
	case "!=":
		return got != c.value
	default:
		return got != "" && got != "false"
	}
}

func envName(s string) string {
	return strings.ToUpper(strings.ReplaceAll(s, "-", "_"))
}

func inputEnv(id string) string       { return "INPUT_" + envName(id) }
func outputEnv(id string) string      { return "STEP_" + envName(id) + "_OUTPUT" }
func fieldEnv(step, id string) string { return "STEP_" + envName(step) + "_FIELD_" + envName(id) }

// maxEnvValue keeps long agent output under the kernel's limit on
// environment size.
const maxEnvValue = 32 * 1024

// Env returns the values as environment variables for shell steps.
func (v Values) Env() []string {
	out := []string{"WORKSPACE=" + v.Workspace}
	set := func(k, val string) {
		if len(val) > maxEnvValue {
			val = val[:maxEnvValue]
		}
		out = append(out, k+"="+strings.ReplaceAll(val, "\x00", ""))
	}
	for k, val := range v.Inputs {
		set(inputEnv(k), val)
	}
	for k, val := range v.Outputs {
		set(outputEnv(k), val)
	}
	for step, fields := range v.Fields {
		for k, val := range fields {
			set(fieldEnv(step, k), val)
		}
	}
	return out
}
