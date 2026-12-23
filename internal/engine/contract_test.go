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

func startWithWorkspace(t *testing.T, src string, ws workspace.Workspace, fn func(ctx context.Context, n int, req harness.Request) (string, error)) *fixture {
	t.Helper()
	w, issues := workflow.Parse([]byte("name: Test\n" + src))
	if len(issues) > 0 {
		t.Fatalf("workflow issues: %v", issues)
	}
	f := newFixture(t, fn)
	f.ws = ws.Path
	f.open()
	t.Cleanup(f.e.Close)
	f.must(f.e.Start("r", "Run", "s/t", w, map[string]string{}, ws))
	return f
}

func TestScaffoldCopiedBeforeSnapshotAndRecorded(t *testing.T) {
	scaffoldDir := t.TempDir()
	contractBody := "# Stage 1\n\n## Inputs\n- `input.txt`\n\nDo NOT load: secrets.md\n"
	if err := os.MkdirAll(filepath.Join(scaffoldDir, "stages/01"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scaffoldDir, "stages/01/CONTEXT.md"), []byte(contractBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scaffoldDir, "stages/01/input.txt"), []byte("do not inline me"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.New("new", filepath.Join(t.TempDir(), "ws"))
	if err != nil {
		t.Fatal(err)
	}
	var gotPrompt string
	f := startWithWorkspace(t, `
scaffold: "`+scaffoldDir+`"
steps:
  - id: stage1
    type: agent
    contract: stages/01/CONTEXT.md
    do_not_load: [archive/]
`, ws, func(_ context.Context, _ int, req harness.Request) (string, error) {
		gotPrompt = req.Prompt
		return "done", nil
	})
	f.wait(Succeeded)

	if !strings.Contains(gotPrompt, "# Stage 1") {
		t.Errorf("contract text missing from prompt:\n%s", gotPrompt)
	}
	if strings.Contains(gotPrompt, "do not inline me") {
		t.Errorf("referenced input file was auto-inlined into prompt:\n%s", gotPrompt)
	}
	if !strings.Contains(gotPrompt, "Do NOT load or read: archive/, secrets.md") {
		t.Errorf("merged do_not_load missing from prompt:\n%s", gotPrompt)
	}

	// Base snapshot was taken after scaffold copy, so no changes appear yet.
	runWS, err := f.e.Workspace("r")
	f.must(err)
	changes, err := runWS.Changes()
	f.must(err)
	if len(changes) != 0 {
		t.Errorf("expected no changes from scaffolded baseline, got %+v", changes)
	}

	raw, err := f.e.Get("r")
	f.must(err)
	var saved Run
	f.must(json.Unmarshal(raw, &saved))
	if saved.Scaffold != scaffoldDir {
		t.Errorf("Run.Scaffold = %q, want %q", saved.Scaffold, scaffoldDir)
	}
}

func TestCheckFileAgentPass(t *testing.T) {
	ws, err := workspace.New("scratch", filepath.Join(t.TempDir(), "ws"))
	if err != nil {
		t.Fatal(err)
	}
	f := startWithWorkspace(t, `
steps:
  - id: check
    type: agent
    prompt: Check the output.
    check_file: out/check.md
`, ws, func(_ context.Context, _ int, req harness.Request) (string, error) {
		if !strings.Contains(req.Prompt, "out/check.md") {
			t.Errorf("prompt missing check_file instruction:\n%s", req.Prompt)
		}
		if err := os.MkdirAll(filepath.Join(req.Dir, "out"), 0o755); err != nil {
			return "", err
		}
		return "checked", os.WriteFile(filepath.Join(req.Dir, "out/check.md"), []byte("\nPASS\nAll good.\n"), 0o644)
	})
	f.wait(Succeeded)
}

func TestCheckFileAgentFailTriggersOnFail(t *testing.T) {
	ws, err := workspace.New("scratch", filepath.Join(t.TempDir(), "ws"))
	if err != nil {
		t.Fatal(err)
	}
	var prompts []string
	f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    prompt: Write draft.
  - id: check
    type: agent
    prompt: Verify draft.
    check_file: out/check.md
    on_fail: { retry: draft, max: 2 }
`, ws, func(_ context.Context, n int, req harness.Request) (string, error) {
		prompts = append(prompts, req.Prompt)
		if err := os.MkdirAll(filepath.Join(req.Dir, "out"), 0o755); err != nil {
			return "", err
		}
		switch n {
		case 2:
			return "bad intro", os.WriteFile(filepath.Join(req.Dir, "out/check.md"), []byte("fail: fix intro\n"), 0o644)
		case 4:
			return "ok now", os.WriteFile(filepath.Join(req.Dir, "out/check.md"), []byte("pass\n"), 0o644)
		default:
			return "drafted", nil
		}
	})
	f.wait(Succeeded)

	if len(prompts) != 4 {
		t.Fatalf("got %d attempts, want 4", len(prompts))
	}
	if !strings.Contains(prompts[2], "fix intro") {
		t.Errorf("retry prompt missing check_file reason:\n%s", prompts[2])
	}
}

func TestCheckFileMissingAndMalformed(t *testing.T) {
	cases := map[string]struct {
		write string
		want  string
	}{
		"missing":   {"", "out/check.md"},
		"malformed": {"looks fine\n", "out/check.md"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ws, err := workspace.New("scratch", filepath.Join(t.TempDir(), "ws"))
			if err != nil {
				t.Fatal(err)
			}
			f := startWithWorkspace(t, `
steps:
  - id: check
    type: agent
    prompt: Verify.
    check_file: out/check.md
`, ws, func(_ context.Context, _ int, req harness.Request) (string, error) {
				if tc.write != "" {
					if err := os.MkdirAll(filepath.Join(req.Dir, "out"), 0o755); err != nil {
						return "", err
					}
					return "done", os.WriteFile(filepath.Join(req.Dir, "out/check.md"), []byte(tc.write), 0o644)
				}
				return "done", nil
			})
			got := f.wait(Failed)
			msg := got.Steps["check"].Error
			if !strings.Contains(msg, tc.want) {
				t.Errorf("error = %q, want substring %q", msg, tc.want)
			}
		})
	}
}

func TestCheckFileShellFailTriggersOnFail(t *testing.T) {
	ws, err := workspace.New("scratch", filepath.Join(t.TempDir(), "ws"))
	if err != nil {
		t.Fatal(err)
	}
	var prompts []string
	f := startWithWorkspace(t, `
steps:
  - id: draft
    type: agent
    prompt: Build site.
  - id: check
    type: shell
    run: |
      mkdir -p out
      if [ ! -f fixed ]; then
        printf 'fail: broken link\n' > out/check.md
      else
        printf 'pass\n' > out/check.md
      fi
    check_file: out/check.md
    on_fail: { retry: draft, max: 2 }
`, ws, func(_ context.Context, n int, req harness.Request) (string, error) {
		prompts = append(prompts, req.Prompt)
		if n == 2 {
			if err := os.WriteFile(filepath.Join(req.Dir, "fixed"), []byte("1"), 0o644); err != nil {
				return "", err
			}
		}
		return "done", nil
	})
	f.wait(Succeeded)

	if len(prompts) != 2 {
		t.Fatalf("got %d agent attempts, want 2", len(prompts))
	}
	if !strings.Contains(prompts[1], "broken link") {
		t.Errorf("retry prompt missing shell check_file reason:\n%s", prompts[1])
	}
}
