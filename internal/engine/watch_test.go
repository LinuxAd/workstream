package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

func TestWatchRunSkipsOrchestratorsButNotTheirChildren(t *testing.T) {
	watched := make(chan Summary, 2)
	dir := t.TempDir()
	e, err := New(Options{
		Dir:      dir,
		OnUpdate: func(Update) {},
		Notify:   func(Summary, string) {},
		WatchRun: func(run Summary, runDir, ws string) {
			if _, err := os.Stat(filepath.Join(runDir, "run.json")); err != nil {
				t.Error(err)
			}
			watched <- run
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	wait := workflow.Step{ID: "review", Type: workflow.TypeHandoff}
	parent := &workflow.Workflow{Steps: []workflow.Step{wait, {
		ID: "fanout", Type: workflow.TypeForeach, Needs: []string{wait.ID},
	}}}
	if err := e.Start("parent", "Parent", "test/parent", parent, nil, workspace.Workspace{Path: dir}); err != nil {
		t.Fatal(err)
	}
	child := &workflow.Workflow{Steps: []workflow.Step{wait}}
	if err := e.StartChild("parent", "fanout", "child", "Child", "test/child", child, nil, workspace.Workspace{Path: dir}); err != nil {
		t.Fatal(err)
	}
	e.Close()
	close(watched)
	var ids []string
	for run := range watched {
		ids = append(ids, run.ID)
	}
	if len(ids) != 1 || ids[0] != "child" {
		t.Fatalf("watched %v, want only the child", ids)
	}
}

func TestWatchStepStopsOnSuccess(t *testing.T) {
	dir := t.TempDir()
	data := `{"workflow":{"steps":[{"id":"step","type":"agent"}]},"steps":{"step":{"status":"succeeded","attempts":[]}}}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := WatchStep(&out, dir, "step", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[Workstream] succeeded\n") {
		t.Fatalf("got %q", &out)
	}
}

func TestStepWatchFollowsAttemptsAndPartialWrites(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "events"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func(data string) {
		write(filepath.Join(dir, "tmp"), data)
		if err := os.Rename(filepath.Join(dir, "tmp"), filepath.Join(dir, "run.json")); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	w := stepWatch{out: &out, dir: dir, id: "step"}
	refresh := func() {
		t.Helper()
		if err := w.refresh(); err != nil {
			t.Fatal(err)
		}
	}
	snapshot(`{"workflow":{"steps":[{"id":"step","type":"agent"}]},"steps":{"step":{"status":"running","attempts":[{}]}}}`)
	path := eventPath(dir, "step", 0)
	first := `{"kind":"text","text":"hello\u001b"}` + "\n" + `{"kind":"session","text":"hidden"}` + "\n"
	partial := `{"kind":"text","text":"more"}`
	write(path, first+partial)
	refresh()
	if !strings.Contains(out.String(), "hello\n") || strings.Contains(out.String(), "more") || strings.Contains(out.String(), "hidden") {
		t.Fatalf("unexpected output: %q", &out)
	}
	write(path, first+partial+"\n")
	snapshot(`{"workflow":{"steps":[{"id":"step","type":"agent"}]},"steps":{"step":{"status":"waiting","question":"Ready?","attempts":[{},{}]}}}`)
	write(eventPath(dir, "step", 1), `{"kind":"text","text":"second"}`+"\n")
	refresh()
	refresh()
	// The banner below the status shows the question, so the status does not.
	for _, text := range []string{"hello", "more", "Attempt 2", "second", "[Workstream] waiting\n", "Ready?"} {
		if strings.Count(out.String(), text) != 1 {
			t.Errorf("expected %q once in %q", text, &out)
		}
	}
}

func TestWatchStepBanner(t *testing.T) {
	runDir := filepath.Join(t.TempDir(), "20261220-100000-abc123")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := stepWatch{out: &out, dir: runDir, id: "review"}
	snapshot := func(def, state string) {
		t.Helper()
		data := `{"inputs":{"topic":"cats"},"workflow":{"steps":[{"id":"review",` + def + `}]},"steps":{"review":` + state + `}}`
		tmp := filepath.Join(runDir, "tmp")
		if err := os.WriteFile(tmp, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(runDir, "run.json")); err != nil {
			t.Fatal(err)
		}
		if err := w.refresh(); err != nil {
			t.Fatal(err)
		}
	}
	const orange = "\x1b[38;5;208m"
	const turn = orange + "Your turn:"
	count := func(text string) int { return strings.Count(out.String(), text) }

	snapshot(`"type":"agent"`, `{"status":"running","attempts":[{}]}`)
	if count(orange) != 0 {
		t.Fatalf("a running step has no banner: %q", &out)
	}

	snapshot(`"type":"agent"`, `{"status":"waiting","question":"Which colour?\u001b]52;c;eA==\u0007","attempts":[{}]}`)
	snapshot(`"type":"agent"`, `{"status":"waiting","question":"Which colour?\u001b]52;c;eA==\u0007","attempts":[{}]}`)
	if count(turn) != 1 || count(`workstream answer 20261220-100000-abc123 review "..."`) != 1 {
		t.Errorf("want one banner with the answer command: %q", &out)
	}
	if !strings.Contains(out.String(), "Which colour?") || strings.Contains(out.String(), "\x1b]52") || strings.Contains(out.String(), "\a") {
		t.Errorf("the question must be shown, without control characters: %q", &out)
	}
	if strings.Contains(out.String(), "workstream approve") {
		t.Errorf("an agent question is answered, not approved: %q", &out)
	}

	// The same question after another attempt asks for a new answer.
	snapshot(`"type":"agent"`, `{"status":"waiting","question":"Which colour?\u001b]52;c;eA==\u0007","attempts":[{},{}]}`)
	if count(turn) != 2 {
		t.Errorf("a new attempt shows the banner again: %q", &out)
	}
	snapshot(`"type":"agent"`, `{"status":"waiting","question":"And the size?","attempts":[{},{}]}`)
	if count(turn) != 3 || !strings.Contains(out.String(), "And the size?") {
		t.Errorf("a new question shows the banner again: %q", &out)
	}

	before := count(turn)
	snapshot(`"type":"handoff","revise":"make","message":"Look at {{inputs.topic}}"`, `{"status":"waiting","attempts":[]}`)
	if count(turn) != before+1 {
		t.Errorf("a handoff shows a banner: %q", &out)
	}
	for _, want := range []string{
		"Look at cats",
		`workstream approve 20261220-100000-abc123 review`,
		`workstream revise 20261220-100000-abc123 review "..."`,
	} {
		if count(want) != 1 {
			t.Errorf("want %q once in %q", want, &out)
		}
	}
}

func TestWatchStepBannerOffersRevisionOnlyWhereThereIsSomewhereToSendWork(t *testing.T) {
	runDir := filepath.Join(t.TempDir(), "r1")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"workflow":{"steps":[{"id":"ok","type":"handoff"}]},"steps":{"ok":{"status":"waiting","attempts":[]}}}`
	if err := os.WriteFile(filepath.Join(runDir, "run.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := stepWatch{out: &out, dir: runDir, id: "ok"}
	if err := w.refresh(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "workstream approve r1 ok") || strings.Contains(out.String(), "revise") {
		t.Errorf("got %q", &out)
	}
}

func TestWatchStepBannerSendsAFormToThePage(t *testing.T) {
	runDir := filepath.Join(t.TempDir(), "r1")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"workflow":{"steps":[{"id":"ok","type":"handoff","revise":"make","fields":[{"id":"how","default":"push"}]}]},"steps":{"ok":{"status":"waiting","attempts":[]}}}`
	if err := os.WriteFile(filepath.Join(runDir, "run.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := stepWatch{out: &out, dir: runDir, id: "ok", base: "http://127.0.0.1:4420"}
	if err := w.refresh(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "This handoff has a form. Approve it on the page: http://127.0.0.1:4420/runs/r1\n") ||
		strings.Contains(out.String(), "workstream approve") || !strings.Contains(out.String(), `workstream revise r1 ok "..."`) {
		t.Errorf("got %q", &out)
	}
}
