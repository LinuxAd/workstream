package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/multi-tasker/internal/config"
	"github.com/LinuxAd/multi-tasker/internal/workspace"
)

const flow = "name: Hi\nsteps: [{id: a, type: shell, run: ls}]\n"

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := workspace.Git(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCloneEditPublishSync(t *testing.T) {
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		t.Setenv(k, v)
	}
	remote := filepath.Join(t.TempDir(), "flows.git")
	git(t, t.TempDir(), "init", "-q", "--bare", "-b", "main", remote)
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &Library{cfg}
	if err := l.Add(config.Source{URL: remote}); err != nil {
		t.Fatal(err)
	}
	if err := l.Save("flows", "hi", flow, true); err != nil {
		t.Fatal(err)
	}
	if err := l.Save("flows", "hi", flow, true); err == nil {
		t.Error("create replaced an existing workflow")
	}
	if err := l.Save("flows", "../evil", flow, true); err == nil {
		t.Error("accepted a path as a name")
	}
	if s := l.Sources()[0]; len(s.Changed) != 1 || s.Changed[0] != "hi" || !s.Git {
		t.Errorf("status = %+v", s)
	}
	if err := l.Publish("flows", "add hi"); err != nil {
		t.Fatal(err)
	}
	if s := l.Sources()[0]; len(s.Changed) != 0 || s.Ahead != 0 {
		t.Errorf("status after publishing = %+v", s)
	}

	// Someone else pushes a broken workflow.
	other := filepath.Join(t.TempDir(), "other")
	git(t, t.TempDir(), "clone", "-q", remote, other)
	os.WriteFile(filepath.Join(other, "workflows", "bad.yaml"), []byte("name: ["), 0o644)
	git(t, other, "add", "-A")
	git(t, other, "commit", "-qm", "bad")
	git(t, other, "push", "-q")
	if err := l.Sync("flows"); err != nil {
		t.Fatal(err)
	}
	entries := l.List()
	if len(entries) != 2 || len(entries[0].Issues) == 0 || len(entries[1].Issues) != 0 {
		t.Errorf("entries = %+v", entries)
	}
	if b, _ := os.ReadFile(filepath.Join(cfg.Home, "config.yaml")); !strings.Contains(string(b), "flows") {
		t.Error("source not saved")
	}
}
