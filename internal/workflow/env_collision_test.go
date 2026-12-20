package workflow

import (
	"strings"
	"testing"
)

func TestRejectCollidingShellExports(t *testing.T) {
	for _, tc := range []struct{ name, body, variable string }{
		{"input", "inputs: [{id: foo-bar}, {id: foo_bar}]\nsteps: [{id: review, type: handoff}]", "INPUT_FOO_BAR"},
		{"output", "steps: [{id: foo-bar, type: shell, run: echo}, {id: foo_bar, type: shell, run: echo}]", "STEP_FOO_BAR_OUTPUT"},
		{"composed field", "steps: [{id: x, type: handoff, fields: [{id: y_field_z}]}, {id: x_field_y, type: handoff, fields: [{id: z}]}]", "STEP_X_FIELD_Y_FIELD_Z"},
		{"field and output", "steps: [{id: x, type: handoff, fields: [{id: output}]}, {id: x_field, type: shell, run: echo}]", "STEP_X_FIELD_OUTPUT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, issues := Parse([]byte("name: Collision\n" + tc.body))
			for _, issue := range issues {
				if strings.Contains(issue.Message, "both export "+tc.variable) {
					return
				}
			}
			t.Fatalf("expected collision on %s, got %v", tc.variable, issues)
		})
	}
}
