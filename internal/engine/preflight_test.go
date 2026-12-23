package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

func mustWriteWS(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTestWS(t *testing.T) workspace.Workspace {
	t.Helper()
	ws, err := workspace.New("new", filepath.Join(t.TempDir(), "ws"))
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func requireErrorEvent(t *testing.T, f *fixture, stepID string, wants ...string) {
	t.Helper()
	rawEvents, err := f.e.Events("r", stepID, 0)
	if err != nil {
		t.Fatalf("Events(%s): %v", stepID, err)
	}
	var got string
	for _, raw := range rawEvents {
		var ev harness.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
		if ev.Kind == harness.KindError {
			got = ev.Text
			break
		}
	}
	if got == "" {
		t.Fatalf("expected harness.KindError event for step %s, got %v", stepID, rawEvents)
	}
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("error event %q missing %q", got, w)
		}
	}
}

func TestPreflightMissingStepContext(t *testing.T) {
	ws := newTestWS(t)
	f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    context: [notes/missing.md]
    prompt: Draft it
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return "done", nil
	})
	f.wait(Failed)

	if got := len(f.h.requests); got != 0 {
		t.Fatalf("harness call count = %d, want 0", got)
	}
	step := f.run().Steps["draft"]
	for _, want := range []string{"notes/missing.md", "missing", "context"} {
		if !strings.Contains(step.Error, want) {
			t.Errorf("step.Error = %q, want substring %q", step.Error, want)
		}
	}
	requireErrorEvent(t, f, "draft", "notes/missing.md", "missing", "context")
}

func TestPreflightEmptyContractInput(t *testing.T) {
	ws := newTestWS(t)
	mustWriteWS(t, ws.Path, "stages/02/CONTEXT.md", "# Stage 2\n\n## Inputs\n- `../01/empty.md`\n")
	mustWriteWS(t, ws.Path, "stages/01/empty.md", "")

	f := startWithWorkspace(t, `
steps:
  - id: write
    type: agent
    contract: stages/02/CONTEXT.md
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return "done", nil
	})
	f.wait(Failed)

	if got := len(f.h.requests); got != 0 {
		t.Fatalf("harness call count = %d, want 0", got)
	}
	step := f.run().Steps["write"]
	for _, want := range []string{"stages/01/empty.md", "empty", "contract:stages/02/CONTEXT.md"} {
		if !strings.Contains(step.Error, want) {
			t.Errorf("step.Error = %q, want substring %q", step.Error, want)
		}
	}
	requireErrorEvent(t, f, "write", "stages/01/empty.md", "empty", "contract:stages/02/CONTEXT.md")
}

func TestPreflightRelativeContractInputPasses(t *testing.T) {
	ws := newTestWS(t)
	mustWriteWS(t, ws.Path, "stages/02_script/CONTEXT.md", "# Stage 2\n\n## Inputs\n- Working: `../01_research/output/research.md`\n")
	mustWriteWS(t, ws.Path, "stages/01_research/output/research.md", "facts\n")

	f := startWithWorkspace(t, `
steps:
  - id: script
    type: agent
    contract: stages/02_script/CONTEXT.md
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return "done", nil
	})
	f.wait(Succeeded)

	if got := len(f.h.requests); got != 1 {
		t.Fatalf("harness call count = %d, want 1", got)
	}
}

func TestPreflightMultipleIssuesReportedTogether(t *testing.T) {
	ws := newTestWS(t)
	mustWriteWS(t, ws.Path, "stages/02/CONTEXT.md", strings.Join([]string{
		"# Stage 2",
		"",
		"## Inputs",
		"- `../01/missing_a.md`",
		"- `../01/missing_b.md`",
		"- `../01/zero.md`",
		"- `../../shared/ctx_missing.md`",
	}, "\n"))
	mustWriteWS(t, ws.Path, "stages/01/zero.md", "")

	f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    context: [shared/ctx_missing.md]
    contract: stages/02/CONTEXT.md
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return "done", nil
	})
	f.wait(Failed)

	if got := len(f.h.requests); got != 0 {
		t.Fatalf("harness call count = %d, want 0", got)
	}
	errText := f.run().Steps["draft"].Error
	for _, want := range []string{
		"shared/ctx_missing.md",
		"stages/01/missing_a.md",
		"stages/01/missing_b.md",
		"stages/01/zero.md",
		"context",
		"contract:stages/02/CONTEXT.md",
	} {
		if !strings.Contains(errText, want) {
			t.Errorf("step.Error = %q, want substring %q", errText, want)
		}
	}
	// Deduplicated shared/ctx_missing.md should appear once with first source ("context").
	if got := strings.Count(errText, "shared/ctx_missing.md"); got != 1 {
		t.Errorf("shared/ctx_missing.md appeared %d times in %q, want 1", got, errText)
	}
}

func TestPreflightDirectoryInput(t *testing.T) {
	t.Run("exists", func(t *testing.T) {
		ws := newTestWS(t)
		mustWriteWS(t, ws.Path, "stages/02/CONTEXT.md", "# Stage 2\n\n## Inputs\n- `../01/output/`\n")
		if err := os.MkdirAll(filepath.Join(ws.Path, "stages/01/output"), 0o755); err != nil {
			t.Fatal(err)
		}

		f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    contract: stages/02/CONTEXT.md
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
			return "done", nil
		})
		f.wait(Succeeded)

		if got := len(f.h.requests); got != 1 {
			t.Fatalf("harness call count = %d, want 1", got)
		}
	})

	t.Run("missing", func(t *testing.T) {
		ws := newTestWS(t)
		mustWriteWS(t, ws.Path, "stages/02/CONTEXT.md", "# Stage 2\n\n## Inputs\n- `../01/output/`\n")

		f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    contract: stages/02/CONTEXT.md
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
			return "done", nil
		})
		f.wait(Failed)

		if got := len(f.h.requests); got != 0 {
			t.Fatalf("harness call count = %d, want 0", got)
		}
		step := f.run().Steps["draft"]
		if !strings.Contains(step.Error, "stages/01/output/") || !strings.Contains(step.Error, "missing") {
			t.Errorf("step.Error = %q, want missing stages/01/output/", step.Error)
		}
	})

	t.Run("missing trailing slash on directory", func(t *testing.T) {
		ws := newTestWS(t)
		mustWriteWS(t, ws.Path, "stages/02/CONTEXT.md", "# Stage 2\n\n## Inputs\n- `../01/output`\n")
		if err := os.MkdirAll(filepath.Join(ws.Path, "stages/01/output"), 0o755); err != nil {
			t.Fatal(err)
		}

		f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    contract: stages/02/CONTEXT.md
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
			return "done", nil
		})
		f.wait(Failed)

		if got := len(f.h.requests); got != 0 {
			t.Fatalf("harness call count = %d, want 0", got)
		}
		step := f.run().Steps["draft"]
		if !strings.Contains(step.Error, "invalid path") || !strings.Contains(step.Error, "trailing /") {
			t.Errorf("step.Error = %q, want invalid path mentioning trailing /", step.Error)
		}
	})
}

func TestPreflightInvalidAndEscapingPaths(t *testing.T) {
	ws := newTestWS(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws.Path, "escape-link.md")); err != nil {
		t.Fatal(err)
	}
	mustWriteWS(t, ws.Path, "stages/02/CONTEXT.md", strings.Join([]string{
		"# Stage 2",
		"",
		"## Inputs",
		"- `../../../etc/passwd`",
		"- `../../.git/config`",
		"- `../../escape-link.md`",
	}, "\n"))

	f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    contract: stages/02/CONTEXT.md
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return "done", nil
	})
	f.wait(Failed)

	if got := len(f.h.requests); got != 0 {
		t.Fatalf("harness call count = %d, want 0", got)
	}
	errText := f.run().Steps["draft"].Error
	for _, want := range []string{"../../../etc/passwd", "../../.git/config", "escape-link.md", "invalid path"} {
		if !strings.Contains(errText, want) {
			t.Errorf("step.Error = %q, want substring %q", errText, want)
		}
	}
}

func TestPreflightDoesNotEscalateLadder(t *testing.T) {
	ws := newTestWS(t)
	w, issues := workflow.Parse([]byte("name: Test\nsteps:\n  - {id: draft, type: agent, context: [missing.md], prompt: Draft it}\n"))
	if len(issues) > 0 {
		t.Fatalf("workflow issues: %v", issues)
	}
	f := &ladderFixture{
		fixture: newFixture(t, func(_ context.Context, _ int, _ harness.Request) (string, error) {
			return "done", nil
		}),
		ladder: rungs("small", "large"),
	}
	f.ws = ws.Path
	f.open()
	t.Cleanup(f.e.Close)
	f.must(f.e.Start("r", "Run", "s/t", w, map[string]string{}, ws))
	f.wait(Failed)

	if got := len(f.h.requests); got != 0 {
		t.Fatalf("harness call count = %d, want 0", got)
	}
	if got := len(f.run().Steps["draft"].Attempts); got != 1 {
		t.Fatalf("attempt count = %d, want 1 (no ladder escalation)", got)
	}
}

func TestPreflightNoDeclaredInputsUnchanged(t *testing.T) {
	ws := newTestWS(t)
	f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    prompt: Draft it
`, ws, func(_ context.Context, _ int, _ harness.Request) (string, error) {
		return "done", nil
	})
	f.wait(Succeeded)

	if got := len(f.h.requests); got != 1 {
		t.Fatalf("harness call count = %d, want 1", got)
	}
}
