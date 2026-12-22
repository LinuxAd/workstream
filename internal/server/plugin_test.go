package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/harness"
)

func TestSettingsIncludesUserPluginsAndIsFreeOverlay(t *testing.T) {
	s, home := newTestServer(t)
	dir := filepath.Join(home, "harnesses")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `
name: aider
label: Aider
kind: command
command: [aider, --model, "{{model}}", --message, "{{prompt}}"]
permissions: none
efforts: [low, high]
take_over: [aider, --resume, "{{session}}"]
`
	if err := os.WriteFile(filepath.Join(dir, "aider.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Config.Update(func(c *config.Config) error {
		c.Harnesses = map[string]config.Harness{
			"pi": {Command: []string{"/bin/echo", "{{prompt}}"}},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4400/api/settings", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Plugins []harness.Plugin `json:"plugins"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	byName := map[string]harness.Plugin{}
	for _, p := range body.Plugins {
		byName[p.Name] = p
	}
	aider, ok := byName["aider"]
	if !ok || aider.Label != "Aider" || len(aider.Efforts) != 2 || len(aider.TakeOver) != 3 {
		t.Fatalf("unexpected aider plugin: %+v, ok=%v", aider, ok)
	}
	pi, ok := byName["pi"]
	if !ok || pi.Source != "config" || !pi.SupportsFree || len(pi.Shorthands) == 0 || len(pi.Models) == 0 {
		t.Fatalf("pi config overlay lost metadata: %+v, ok=%v", pi, ok)
	}

	h, err := s.Harness("aider")
	if err != nil {
		t.Fatalf("Harness(aider) error: %v", err)
	}
	if _, ok := h.(harness.Command); !ok {
		t.Fatalf("Harness(aider) = %T, want harness.Command", h)
	}
	if !s.IsFree("pi", "openrouter/free") {
		t.Fatal("expected config-overridden pi with openrouter/free to be treated as free")
	}
	if s.IsFree("pi", "anthropic/claude-sonnet-4") {
		t.Fatal("expected paid model on pi not to be treated as free")
	}
	if s.IsFree("aider", "openrouter/free") {
		t.Fatal("expected non-pi command harness not to be treated as free")
	}
}
