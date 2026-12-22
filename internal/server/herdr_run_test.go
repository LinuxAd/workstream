package server

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/workflow"
)

func TestLayoutRunTargetsItsOwnSpaceAndPanes(t *testing.T) {
	run := engine.Summary{ID: "run1", Title: "Build", Steps: []engine.StepSummary{
		{ID: "build", Name: "Build", Type: workflow.TypeAgent},
		{ID: "prepare", Name: "Prepare", Type: workflow.TypeShell},
		{ID: "check", Name: "Check", Type: workflow.TypeAgent},
		{ID: "approve", Name: "Approve", Type: workflow.TypeHandoff},
		{ID: "verify", Name: "Verify", Type: workflow.TypeAgent},
	}}
	var started []string
	call := func(args ...string) ([]byte, error) {
		if args[0] == "ls" {
			return []byte(`{"spaces":[{"id":"space1","tabs":[{"id":"tab1","terminals":[{"pane":"pane1"}]}]}]}`), nil
		}
		var params struct {
			Name, Space, Pane string
			Focus             *bool
			Argv              []string
		}
		if err := json.Unmarshal([]byte(args[2]), &params); err != nil {
			t.Fatal(err)
		}
		if len(params.Argv) > 0 {
			if !reflect.DeepEqual(params.Argv[:3], []string{"/bin/workstream", "watch-step", "/run dir"}) {
				t.Fatalf("bad viewer argv: %q", params.Argv)
			}
			started = append(started, params.Argv[3])
		}
		switch args[1] {
		case "space.new":
			if params.Name != herdrRunName("Build", "run1") || params.Focus == nil || *params.Focus {
				t.Fatalf("bad space.new: %s", args[2])
			}
			return []byte(`{"space":"space1","tab":"tab1"}`), nil
		case "pane.split":
			if params.Pane != "pane1" {
				t.Fatalf("wrong split target: %s", args[2])
			}
			return []byte(`{"pane":"pane2"}`), nil
		case "tab.new":
			if params.Space != "space1" {
				t.Fatalf("wrong tab target: %s", args[2])
			}
		case "pane.rename":
		default:
			t.Fatalf("unexpected command %v", args)
		}
		return []byte(`{}`), nil
	}
	if err := layoutRun(call, run, "/bin/workstream", "/run dir", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(started, []string{"build", "check", "verify"}) {
		t.Fatalf("started %v", started)
	}
}

func TestLayoutRunWithoutAgentStepsDoesNothing(t *testing.T) {
	run := engine.Summary{Steps: []engine.StepSummary{{ID: "build", Type: workflow.TypeShell}}}
	call := func(args ...string) ([]byte, error) {
		t.Fatalf("unexpected command %v", args)
		return nil, nil
	}
	if err := layoutRun(call, run, "/bin/workstream", "/run dir", "/workspace"); err != nil {
		t.Fatal(err)
	}
}
