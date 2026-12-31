package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/library"
	"github.com/LinuxAd/workstream/internal/telemetry"
	"github.com/LinuxAd/workstream/internal/workflow"
)

func newServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	s, home := newTestServer(t)
	return s.Handler(), home
}

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	s := newServerWithWorkflows(t, map[string]string{"t": `
name: T
inputs: [{id: what, required: true}]
steps:
  - {id: make, type: shell, run: 'echo "$INPUT_WHAT" > out.md'}
  - {id: ok, type: handoff, show: [out.md]}
`})
	return s, s.Config.Home
}

func newServerWithWorkflows(t *testing.T, workflows map[string]string) *Server {
	t.Helper()
	home := t.TempDir()
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, yaml := range workflows {
		if err := os.WriteFile(filepath.Join(src, "workflows", name+".yaml"), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	metrics := telemetry.Open(home, false)
	t.Cleanup(metrics.Close)
	s := &Server{Config: cfg, Library: &library.Library{Config: cfg}, Hub: NewHub(), Port: 4400, Telemetry: metrics,
		Dist: fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}}}
	if err := s.Library.Add(config.Source{Name: "src", Path: src}); err != nil {
		t.Fatal(err)
	}
	openTestEngine(t, s)
	return s
}

func openTestEngine(t *testing.T, s *Server) {
	t.Helper()
	e, err := engine.New(engine.Options{Dir: filepath.Join(s.Config.Home, "runs"), Home: s.Config.Home, Harness: s.Harness, ResolveAgent: s.ResolveAgent,
		MaxParallel: func() int { return 1 }, OnUpdate: s.Hub.Publish, Notify: func(engine.Summary, string) {}, Telemetry: s.Telemetry, StartChild: s.StartChild, Workflow: s.LibraryWorkflow})
	if err != nil {
		t.Fatal(err)
	}
	s.Engine = e
	t.Cleanup(e.Close)
}

func do(h http.Handler, method, path, body string, edit ...func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "localhost:4400"
	for _, e := range edit {
		e(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestLANPasswordSettings(t *testing.T) {
	s, home := newTestServer(t)
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("lan_password: 'test password'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	s.Config = cfg
	if got := cfg.Get().LANPassword; got != "test password" {
		t.Fatalf("password = %q", got)
	}
	h := s.Handler()
	w := do(h, "GET", "/api/settings", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "test password") || strings.Contains(w.Body.String(), "lan_password") {
		t.Fatalf("settings expose password: %d %s", w.Code, w.Body)
	}
	var settings struct{ Config map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	settings.Config["lan_password"] = "replacement"
	b, err := json.Marshal(settings.Config)
	if err != nil {
		t.Fatal(err)
	}
	if w := do(h, "PUT", "/api/settings", string(b)); w.Code != 200 {
		t.Fatal(w.Body)
	}
	cfg, err = config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Get().LANPassword; got != "test password" {
		t.Errorf("saved password = %q", got)
	}
}

func TestGuard(t *testing.T) {
	h, _ := newServer(t)
	origin := func(o string) func(*http.Request) { return func(r *http.Request) { r.Header.Set("Origin", o) } }
	if w := do(h, "GET", "/api/runs", "", func(r *http.Request) { r.Host = "evil.example:4400" }); w.Code != 403 {
		t.Errorf("foreign host: %d", w.Code)
	}
	for _, o := range []string{"https://evil.example", "null", "http://localhost:9999"} {
		if w := do(h, "POST", "/api/runs", "{}", origin(o)); w.Code != 403 {
			t.Errorf("origin %s: %d", o, w.Code)
		}
	}
	if w := do(h, "GET", "/api/runs", "", origin("http://localhost:4400")); w.Code != 200 {
		t.Errorf("own origin: %d", w.Code)
	}
}

func TestLANGuard(t *testing.T) {
	s := &Server{Port: 4400, LANHosts: []string{"192.168.1.10"}, LANPassword: "secret"}
	h := s.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	for _, tt := range []struct {
		name, remote, host, origin, user, password string
		want                                       int
	}{
		{"local", "127.0.0.1:1234", "localhost:4400", "", "", "", 200},
		{"remote needs password", "192.168.1.20:1234", "192.168.1.10:4400", "", "", "", 401},
		{"remote cannot use localhost to bypass auth", "192.168.1.20:1234", "localhost:4400", "", "", "", 401},
		{"invalid remote needs password", "invalid", "localhost:4400", "", "", "", 401},
		{"wrong password", "192.168.1.20:1234", "192.168.1.10:4400", "", "workstream", "wrong", 401},
		{"wrong user", "192.168.1.20:1234", "192.168.1.10:4400", "", "other", "secret", 401},
		{"authenticated", "192.168.1.20:1234", "192.168.1.10:4400", "http://192.168.1.10:4400", "workstream", "secret", 200},
		{"foreign host", "192.168.1.20:1234", "evil.example:4400", "", "workstream", "secret", 403},
		{"foreign origin", "192.168.1.20:1234", "192.168.1.10:4400", "http://evil.example", "workstream", "secret", 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := do(h, "GET", "/", "", func(r *http.Request) {
				r.RemoteAddr, r.Host = tt.remote, tt.host
				if tt.origin != "" {
					r.Header.Set("Origin", tt.origin)
				}
				if tt.user != "" {
					r.SetBasicAuth(tt.user, tt.password)
				}
			})
			if w.Code != tt.want {
				t.Errorf("got %d, want %d", w.Code, tt.want)
			}
			if tt.want == 401 && w.Header().Get("WWW-Authenticate") == "" {
				t.Error("missing authentication challenge")
			}
		})
	}
}

func TestRunThroughTheAPI(t *testing.T) {
	h, _ := newServer(t)
	if w := do(h, "POST", "/api/runs", `{"source":"src","name":"t"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "What is required") {
		t.Errorf("missing input: %d %s", w.Code, w.Body)
	}
	w := do(h, "POST", "/api/runs", `{"source":"src","name":"t","inputs":{"what":"hello"}}`)
	var started struct{ ID string }
	json.Unmarshal(w.Body.Bytes(), &started)
	if started.ID == "" {
		t.Fatal(w.Body)
	}
	base := "/api/runs/" + started.ID
	for end := time.Now().Add(5 * time.Second); !strings.Contains(do(h, "GET", "/api/runs", "").Body.String(), `"status":"waiting","created_at"`); {
		if time.Now().After(end) {
			t.Fatal(do(h, "GET", base, "").Body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if b := do(h, "GET", base+"/file?path=out.md", "").Body.String(); !strings.Contains(b, "hello") {
		t.Error(b)
	}
	if w := do(h, "GET", base+"/file?path=../run.json", ""); w.Code == 200 {
		t.Error("read a file outside the workspace")
	}
	if w := do(h, "PUT", base+"/file", `{"path":"out.md","content":"edited"}`); w.Code != 200 {
		t.Error(w.Body)
	}
	if b := do(h, "GET", base+"/changes", "").Body.String(); !strings.Contains(b, "+edited") {
		t.Error(b)
	}
	if w := do(h, "POST", base+"/steps/ok/approve", `{}`); w.Code != 200 {
		t.Error(w.Body)
	}
	if b := do(h, "GET", base, "").Body.String(); !strings.Contains(b, `"status":"succeeded","created_at"`) {
		t.Error(b)
	}
	if w := do(h, "GET", "/runs/anything", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "app") {
		t.Error("client routes should serve the app")
	}
	if w := do(h, "GET", "/api/nope", ""); w.Code != 404 {
		t.Errorf("unknown API path: %d", w.Code)
	}
}

func TestFenced(t *testing.T) {
	in := "Sure:\n```yaml\nname: X\nprompt: |\n  ```js\n  ```\n```\nEnjoy"
	if got := fenced(in); got != "name: X\nprompt: |\n  ```js\n  ```\n" {
		t.Errorf("got %q", got)
	}
}

func TestAgentChoicesAtStart(t *testing.T) {
	h, _ := newServer(t)
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "workflows"), 0o755)
	os.WriteFile(filepath.Join(src, "workflows", "a.yaml"), []byte(`
name: A
defaults: {harness: one, model: original}
steps:
  - {id: plain, type: agent, prompt: go}
  - {id: named, type: agent, harness: one, prompt: go}
  - {id: pinned, type: agent, model: pinned, prompt: go}
`), 0o644)
	if w := do(h, "POST", "/api/sources", `{"name":"agents","path":"`+src+`"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	var settings struct{ Config map[string]any }
	json.Unmarshal(do(h, "GET", "/api/settings", "").Body.Bytes(), &settings)
	settings.Config["harnesses"] = map[string]any{"one": map[string]any{"command": []string{"echo", "from one"}}, "two": map[string]any{"command": []string{"echo", "from two"}}}
	b, _ := json.Marshal(settings.Config)
	if w := do(h, "PUT", "/api/settings", string(b)); w.Code != 200 {
		t.Fatal(w.Body)
	}

	if w := do(h, "POST", "/api/runs", `{"source":"agents","name":"a","harness":"nope"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "nope") {
		t.Errorf("unknown harness: %d %s", w.Code, w.Body)
	}
	sourceBefore, err := os.ReadFile(filepath.Join(src, "workflows", "a.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	start := func(body string) engine.Run {
		t.Helper()
		var started struct{ ID string }
		w := do(h, "POST", "/api/runs", body)
		if w.Code != 200 {
			t.Fatal(w.Body)
		}
		json.Unmarshal(w.Body.Bytes(), &started)
		var run engine.Run
		for end := time.Now().Add(5 * time.Second); run.Status != engine.Succeeded; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%+v", run)
			}
			json.Unmarshal(do(h, "GET", "/api/runs/"+started.ID, "").Body.Bytes(), &run)
		}
		return run
	}

	run := start(`{"source":"agents","name":"a","harness":"two","model":"  chosen  "}`)
	if run.Workflow.Defaults.Model != "chosen" {
		t.Errorf("run model = %q", run.Workflow.Defaults.Model)
	}
	for id, want := range map[string]string{"plain": "from two", "named": "from one", "pinned": "from two"} {
		step := run.Steps[id]
		if step.Output != want {
			t.Errorf("%s output = %q, want %q", id, step.Output, want)
		}
	}
	for id, want := range map[string]string{"plain": "chosen", "named": "chosen", "pinned": "pinned"} {
		if got := run.Steps[id].Attempts[0].Model; got != want {
			t.Errorf("%s model = %q, want %q", id, got, want)
		}
	}

	run = start(`{"source":"agents","name":"a","harness":" two ","model":"   "}`)
	if run.Workflow.Defaults.Harness != "two" || run.Workflow.Defaults.Model != "" {
		t.Errorf("switched defaults = %+v", run.Workflow.Defaults)
	}
	run = start(`{"source":"agents","name":"a","harness":"   ","model":"   "}`)
	if run.Workflow.Defaults.Model != "original" {
		t.Errorf("blank model replaced workflow default: %q", run.Workflow.Defaults.Model)
	}
	if got := run.Steps["plain"].Attempts[0].Model; got != "original" {
		t.Errorf("blank model attempt = %q", got)
	}
	sourceAfter, err := os.ReadFile(filepath.Join(src, "workflows", "a.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sourceAfter) != string(sourceBefore) {
		t.Errorf("source workflow changed:\n%s", sourceAfter)
	}
}

func TestPiDispatchThroughAPI(t *testing.T) {
	h, _ := newServer(t)
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "workflows", "a.yaml"), []byte("name: A\ndefaults: {harness: one, model: sonnet}\nsteps: [{id: work, type: agent, prompt: go}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(src, "fake-pi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "POST", "/api/sources", `{"name":"pi-test","path":"`+src+`"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	var settings struct{ Config config.Config }
	if err := json.Unmarshal(do(h, "GET", "/api/settings", "").Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	settings.Config.DefaultHarness = "one"
	settings.Config.DefaultModel = ""
	for _, tc := range []struct {
		name, model   string
		command, want []string
	}{
		{"selected", "provider/model", []string{bin, "-p"}, []string{"-p", "--model", "provider/model"}},
		{"blank-switch", "", []string{bin, "-p"}, []string{"-p"}},
		{"placeholder", "provider/model", []string{bin, "--model", "{{model}}", "-p"}, []string{"--model", "provider/model", "-p"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings.Config.Harnesses = map[string]config.Harness{"one": {Command: []string{"echo"}}, "pi": {Command: tc.command}}
			b, _ := json.Marshal(settings.Config)
			if w := do(h, "PUT", "/api/settings", string(b)); w.Code != 200 {
				t.Fatal(w.Body)
			}
			body, _ := json.Marshal(map[string]string{"source": "pi-test", "name": "a", "harness": "pi", "model": tc.model})
			w := do(h, "POST", "/api/runs", string(body))
			if w.Code != 200 {
				t.Fatal(w.Body)
			}
			var started struct{ ID string }
			if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
				t.Fatal(err)
			}
			var run engine.Run
			for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if err := json.Unmarshal(do(h, "GET", "/api/runs/"+started.ID, "").Body.Bytes(), &run); err != nil {
					t.Fatal(err)
				}
				if run.Status == engine.Succeeded {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("run: %+v", run)
				}
			}
			if got, want := run.Steps["work"].Output, strings.Join(tc.want, "\n"); strings.TrimSpace(got) != want {
				t.Errorf("argv output = %q, want %q", got, want)
			}
		})
	}
}

func TestPiIsBuiltIn(t *testing.T) {
	s, _ := newTestServer(t)
	bin := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(bin))
	models := map[string]string{"opus": "openrouter/x"}
	h, err := s.findHarness(config.Config{DefaultHarness: "pi", PiModels: models}, "pi")
	if err != nil {
		t.Fatal(err)
	}
	if pi, ok := h.(harness.Pi); !ok || pi.Bin != bin || !maps.Equal(pi.Models, models) {
		t.Errorf("harness = %#v", h)
	}
	var settings struct{ Found map[string]bool }
	if err := json.Unmarshal(do(s.Handler(), "GET", "/api/settings", "").Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.Found["pi"] {
		t.Errorf("found = %v", settings.Found)
	}

	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if _, err := s.findHarness(config.Config{}, "pi"); err == nil || !strings.Contains(err.Error(), "Pi is not installed") {
		t.Errorf("missing Pi: %v", err)
	}
}

func TestCustomPiCommandIsKept(t *testing.T) {
	s, _ := newTestServer(t)
	argv := []string{"pi", "-p", "--model", "x"}
	h, err := s.findHarness(config.Config{Harnesses: map[string]config.Harness{"pi": {Command: argv}}}, "pi")
	if err != nil {
		t.Fatal(err)
	}
	if pi, ok := h.(harness.PiCommand); !ok || !slices.Equal(pi.Argv, argv) {
		t.Errorf("harness = %#v", h)
	}
}

func TestChildInheritsRunAgentDefaults(t *testing.T) {
	s, _ := newTestServer(t)
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "workflows", "own.yaml"), []byte(`
name: Own
defaults: {model: child}
steps: [{id: ok, type: handoff}]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "workflows", "different.yaml"), []byte(`
name: Different
defaults: {harness: claude}
steps: [{id: ok, type: handoff}]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := do(s.Handler(), "POST", "/api/sources", `{"name":"children","path":"`+src+`"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	parent := engine.Run{WorkflowID: "src/t", Workflow: &workflow.Workflow{Defaults: workflow.AgentSettings{Harness: "pi", Model: "provider/model"}}}
	for _, tc := range []struct {
		ref, harness, model string
	}{
		{ref: "t", harness: "pi", model: "provider/model"},
		{ref: "children/own", harness: "pi", model: "child"},
		{ref: "children/different", harness: "claude", model: ""},
	} {
		id, err := s.StartChild(parent, "each", tc.ref, "Child", map[string]string{"what": "hello"})
		if err != nil {
			t.Fatal(err)
		}
		b, err := s.Engine.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		var child engine.Run
		if err := json.Unmarshal(b, &child); err != nil {
			t.Fatal(err)
		}
		if child.Workflow.Defaults.Harness != tc.harness || child.Workflow.Defaults.Model != tc.model {
			t.Errorf("%s defaults = %+v", tc.ref, child.Workflow.Defaults)
		}
	}
}

func TestContinueWithHarnessThroughAPI(t *testing.T) {
	h, _ := newServer(t)
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "workflows"), 0o755)
	os.WriteFile(filepath.Join(src, "workflows", "a.yaml"), []byte(`
name: A
steps: [{id: work, type: agent, harness: one, prompt: do the work}]
`), 0o644)
	if w := do(h, "POST", "/api/sources", `{"name":"agents","path":"`+src+`"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	var settings struct{ Config config.Config }
	json.Unmarshal(do(h, "GET", "/api/settings", "").Body.Bytes(), &settings)
	settings.Config.DefaultModel = "sonnet"
	settings.Config.Telemetry = true
	settings.Config.Harnesses = map[string]config.Harness{
		"one": {Command: []string{"false"}},
		"two": {Command: []string{"echo", "continued"}},
	}
	b, _ := json.Marshal(settings.Config)
	if w := do(h, "PUT", "/api/settings", string(b)); w.Code != 200 {
		t.Fatal(w.Body)
	}

	var started struct{ ID string }
	w := do(h, "POST", "/api/runs", `{"source":"agents","name":"a"}`)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	json.Unmarshal(w.Body.Bytes(), &started)
	id := started.ID
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var run engine.Run
		json.Unmarshal(do(h, "GET", "/api/runs/"+id, "").Body.Bytes(), &run)
		if run.Status == engine.Failed {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("run = %+v", run)
		}
	}
	base := "/api/runs/" + id + "/steps/work/rerun"
	if w := do(h, "POST", base, `{"keep":true,"harness":"missing"}`); w.Code != 400 {
		t.Fatalf("invalid continuation: %d %s", w.Code, w.Body)
	}
	if counts := decodeAPI[telemetry.Data](t, testAPI(t, h, "GET", "/api/telemetry", nil, 200)).Counts; counts["action/rerun"] != 0 {
		t.Fatalf("failed continuation counted: %v", counts)
	}
	var before engine.Run
	json.Unmarshal(do(h, "GET", "/api/runs/"+id, "").Body.Bytes(), &before)
	if len(before.Steps["work"].Attempts) != 1 || before.Steps["work"].Status != engine.Failed {
		t.Fatalf("invalid choice reset the step: %+v", before.Steps["work"])
	}
	if w := do(h, "POST", base, `{"keep":true,"harness":"two","model":"chosen","all":true}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if counts := decodeAPI[telemetry.Data](t, testAPI(t, h, "GET", "/api/telemetry", nil, 200)).Counts; counts["action/rerun"] != 1 {
		t.Fatalf("successful continuation not counted: %v", counts)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var run engine.Run
		json.Unmarshal(do(h, "GET", "/api/runs/"+id, "").Body.Bytes(), &run)
		if run.Status == engine.Succeeded {
			a := run.Steps["work"].Attempts[1]
			if a.Harness != "two" || a.Model != "chosen" || a.Output != "continued" {
				t.Errorf("continued attempt = %+v", a)
			}
			if run.AgentOverride == nil || run.AgentOverride.Harness != "two" || run.Workflow.Steps[0].Harness != "one" {
				t.Errorf("override scope = %+v, workflow harness %q", run.AgentOverride, run.Workflow.Steps[0].Harness)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatalf("run = %+v", run)
		}
	}
}

func TestOpenHerdr(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	put := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(opener(), "exit 0")
	// The window is not ready the first time it is asked.
	put("herdr-app", `if [ "$1" = ls ]; then
  [ -e '`+bin+`/ready' ] || { touch '`+bin+`/ready'; exit 1; }
  echo '{"spaces":[{"id":"far","folder":"/known","machine":"vps"},{"id":"other","name":"Workstream · Other (another)","folder":"/known"},{"id":"sp1","folder":"/known","machine":null},{"id":"own","name":"Workstream · My run (run1)","folder":"/watched"}]}'
else echo "$2 $3" >> '`+log+`'; fi`)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	for _, c := range []struct {
		dir  string
		argv []string
		want string
	}{
		{"/new", nil, `space.new {"folder":"/new","name":"My run","tab":"shell"}`},
		{"/known", nil, `space.select {"id":"sp1"}`},
		{"/watched", nil, `space.select {"id":"own"}`},
		{"/known", []string{"claude"}, `tab.new {"argv":["claude"],"folder":"/known","name":"shell","space":"sp1"}`},
	} {
		os.Remove(log)
		if err := openHerdr(c.dir, "My run", "run1", "shell", c.argv); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(log); strings.TrimSpace(string(got)) != c.want {
			t.Errorf("%s %v: %s", c.dir, c.argv, got)
		}
	}

	put("herdr-app", `[ "$1" = ls ] && echo '{"spaces":[]}' || { echo '{"error":"no such folder"}'; exit 1; }`)
	if err := openHerdr("/new", "My run", "run1", "shell", nil); err == nil || !strings.Contains(err.Error(), "no such folder") {
		t.Errorf("err = %v", err)
	}
}

func testAPI(t *testing.T, h http.Handler, method, path string, in any, status int) []byte {
	t.Helper()
	var b []byte
	if in != nil {
		var err error
		b, err = json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
	}
	w := do(h, method, path, string(b))
	if w.Code != status {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	return w.Body.Bytes()
}

func decodeAPI[T any](t *testing.T, b []byte) T {
	t.Helper()
	var data T
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return data
}

func telemetrySettings(t *testing.T, h http.Handler) config.Config {
	t.Helper()
	return decodeAPI[struct{ Config config.Config }](t, testAPI(t, h, "GET", "/api/settings", nil, 200)).Config
}

func wantTelemetry(t *testing.T, h http.Handler, starts, counts map[string]uint64) {
	t.Helper()
	b := testAPI(t, h, "GET", "/api/telemetry", nil, 200)
	got := decodeAPI[telemetry.Data](t, b)
	if got.Version != 1 || !maps.Equal(got.Starts, starts) || !maps.Equal(got.Counts, counts) || strings.Contains(string(b), "private sentinel") {
		t.Fatalf("telemetry = %s, want version 1, starts %v and counts %v, with no private content", b, starts, counts)
	}
}

func waitForRun(t *testing.T, h http.Handler, path string, ready func(engine.Run) bool) engine.Run {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b := testAPI(t, h, "GET", path, nil, 200)
		if run := decodeAPI[engine.Run](t, b); ready(run) {
			return run
		}
		if time.Now().After(end) {
			t.Fatalf("run did not reach expected state: %s", b)
		}
	}
}

func TestTelemetryAPI(t *testing.T) {
	h, _ := newServer(t)
	settings := telemetrySettings(t, h)
	if settings.Telemetry {
		t.Fatal("telemetry must default off")
	}
	feedback := func(choice string, status int) {
		t.Helper()
		testAPI(t, h, "POST", "/api/telemetry/missing", map[string]string{"choice": choice}, status)
	}
	run := func() {
		t.Helper()
		in := map[string]any{"source": "src", "name": "t", "inputs": map[string]string{"what": "private sentinel"}}
		started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/runs", in, 200))
		path := "/api/runs/" + started.ID
		waitForRun(t, h, path, func(r engine.Run) bool { return r.Status == engine.Waiting })
		testAPI(t, h, "POST", path+"/steps/ok/approve", map[string]string{}, 200)
	}
	feedback("other", 400)
	run()
	wantTelemetry(t, h, nil, nil)
	settings.Telemetry = true
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	feedback("private sentinel", 400)
	feedback("other", 200)
	run()
	starts := map[string]uint64{"root/scratch/0/1/1/0/linear": 1}
	counts := map[string]uint64{"missing/other": 1, "action/approve": 1, "outcome/root/succeeded": 1}
	wantTelemetry(t, h, starts, counts)
	settings.Telemetry = false
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	feedback("other", 400)
	run()
	wantTelemetry(t, h, starts, counts)
	testAPI(t, h, "DELETE", "/api/telemetry", nil, 200)
	wantTelemetry(t, h, nil, nil)
}

func TestTelemetryWorkflowSaves(t *testing.T) {
	h, _ := newServer(t)
	settings := telemetrySettings(t, h)
	settings.Telemetry = true
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	path := "/api/workflows/src/another"
	in := map[string]any{"create": true, "yaml": "name: private sentinel\nsteps: [{id: ok, type: handoff}]"}
	testAPI(t, h, "PUT", path, in, 200)
	testAPI(t, h, "PUT", path, in, 400) // duplicate create
	wantTelemetry(t, h, nil, map[string]uint64{"workflow/create": 1})
	in["create"] = false
	in["yaml"] = "name: Edited\nsteps: [{id: ok, type: handoff}]"
	testAPI(t, h, "PUT", path, in, 200)
	testAPI(t, h, "PUT", "/api/workflows/missing/another", in, 404)
	wantTelemetry(t, h, nil, map[string]uint64{"workflow/create": 1, "workflow/edit": 1})
}

func TestTelemetryDrafts(t *testing.T) {
	h, _ := newServer(t)
	settings := telemetrySettings(t, h)
	settings.Telemetry = true
	valid := "name: Draft\nsteps: [{id: ok, type: handoff}]"
	settings.Harnesses = map[string]config.Harness{
		"succeeded": {Command: []string{"printf", "%s", valid}},
		"invalid":   {Command: []string{"printf", "%s", "private sentinel: not a workflow"}},
		"failed":    {Command: []string{"sh", "-c", "echo 'private sentinel' >&2; exit 1"}},
	}
	want := map[string]uint64{}
	for _, kind := range []string{"new", "revise"} {
		for _, outcome := range []string{"succeeded", "invalid", "failed"} {
			t.Run(kind+"/"+outcome, func(t *testing.T) {
				settings.DefaultHarness = outcome
				testAPI(t, h, "PUT", "/api/settings", settings, 200)
				in := map[string]string{"request": " \n "}
				if kind == "revise" {
					in["current"] = valid
				}
				testAPI(t, h, "POST", "/api/draft", in, 400)
				wantTelemetry(t, h, nil, want)
				in["request"] = "private sentinel"
				if outcome == "failed" {
					testAPI(t, h, "POST", "/api/draft", in, 400)
				} else {
					draft := decodeAPI[checked](t, testAPI(t, h, "POST", "/api/draft", in, 200))
					if (len(draft.Issues) > 0) != (outcome == "invalid") {
						t.Fatalf("unexpected draft issues: %v", draft.Issues)
					}
				}
				want["draft/"+kind+"/"+outcome] = 1
				wantTelemetry(t, h, nil, want)
			})
		}
	}
}

func TestTelemetryStepActions(t *testing.T) {
	h, _ := newServer(t)
	settings := telemetrySettings(t, h)
	settings.DefaultHarness = "test"
	// The agent asks a question once per workspace, then reaches the handoff.
	settings.Harnesses = map[string]config.Harness{"test": {Command: []string{"sh", "-c", `
if [ -e asked ]; then echo done; else touch asked; echo 'NEEDS HUMAN: Which region?'; fi`}}}
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	const src = `
name: Action test
steps:
  - {id: agent, type: agent, prompt: go}
  - {id: review, type: handoff, revise: agent, fields: [{id: result, required: true}]}
  - {id: check, type: shell, run: exit 1}
`
	testAPI(t, h, "PUT", "/api/workflows/src/actions", map[string]any{"yaml": src, "create": true}, 200)
	settings.Telemetry = true
	testAPI(t, h, "PUT", "/api/settings", settings, 200)
	started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/runs", map[string]string{"source": "src", "name": "actions"}, 200))
	path := "/api/runs/" + started.ID
	action := func(step, action string, in map[string]any, status int) {
		t.Helper()
		testAPI(t, h, "POST", path+"/steps/"+step+"/"+action, in, status)
	}
	starts := map[string]uint64{"root/scratch/1/1/1/0/linear": 1}
	counts := map[string]uint64{}
	waitForRun(t, h, path, func(r engine.Run) bool { return r.Steps["agent"].Question != "" })
	action("agent", "answer", map[string]any{"text": " "}, 400)
	action("check", "rerun", map[string]any{}, 400) // dependencies not finished
	action("agent", "unknown", map[string]any{}, 404)
	wantTelemetry(t, h, starts, counts)
	action("agent", "answer", map[string]any{"text": "private sentinel"}, 200)
	counts["action/answer"] = 1
	waitForRun(t, h, path, func(r engine.Run) bool { return r.Steps["review"].Status == engine.Waiting })
	action("review", "approve", map[string]any{}, 400) // missing required field
	action("review", "revise", map[string]any{}, 400)  // empty feedback
	wantTelemetry(t, h, starts, counts)
	action("review", "revise", map[string]any{"text": "private sentinel"}, 200)
	counts["action/revise"] = 1
	waitForRun(t, h, path, func(r engine.Run) bool { return r.Steps["review"].Status == engine.Waiting })
	action("review", "approve", map[string]any{"fields": map[string]string{"result": "private sentinel"}}, 200)
	counts["action/approve"] = 1
	waitForRun(t, h, path, func(r engine.Run) bool { return r.Status == engine.Failed })
	counts["outcome/root/failed"] = 1
	wantTelemetry(t, h, starts, counts)
	action("check", "rerun", map[string]any{}, 200)
	counts["action/rerun"] = 1
	waitForRun(t, h, path, func(r engine.Run) bool { return r.Status == engine.Failed })
	counts["outcome/root/failed"] = 2
	wantTelemetry(t, h, starts, counts)
	action("check", "accept", map[string]any{}, 200)
	counts["outcome/root/succeeded"] = 1
	wantTelemetry(t, h, starts, counts) // accept changes the outcome, not the action counts
}

const launchChild = `
name: Child
steps:
  - {id: work, type: agent, harness: pinned, model: pinned-model, prompt: do the work}
`

func commandHarness(name string) config.Harness {
	return config.Harness{Command: []string{"echo", name + ":{{model}}"}}
}

func TestLaunchAgentAPI(t *testing.T) {
	const root = `
name: Root
steps:
  - {id: each, type: foreach, items: '["one"]', workflow: child}
`
	s := newServerWithWorkflows(t, map[string]string{
		"root": root, "with-default": root + "defaults: {harness: workflow}\n", "child": launchChild,
	})
	h := s.Handler()
	cfg := telemetrySettings(t, h)
	cfg.DefaultHarness, cfg.DefaultModel = "settings", "settings-model"
	cfg.Harnesses = map[string]config.Harness{}
	for _, name := range []string{"pinned", "settings", "workflow", "direct", "chosen"} {
		cfg.Harnesses[name] = commandHarness(name)
	}
	testAPI(t, h, "PUT", "/api/settings", cfg, 200)
	testAPI(t, h, "POST", "/api/runs", json.RawMessage(`{"source":"src","name":"root","launch_agent":{"harness":"missing"}}`), 400)
	entries, err := os.ReadDir(filepath.Join(s.Config.Home, "runs"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid launch created workspace: %v", entries)
	}

	for _, tc := range []struct {
		name, body             string
		wantLaunch             *engine.AgentChoice
		wantHarness, wantModel string
	}{
		{"omitted", `{"source":"src","name":"root"}`, nil, "pinned", "pinned-model"},
		{"whitespace only", `{"source":"src","name":"root","launch_agent":{"harness":" ","model":" "}}`, nil, "pinned", "pinned-model"},
		{"explicit pair", `{"source":"src","name":"root","launch_agent":{"harness":" chosen ","model":" selected "}}`, &engine.AgentChoice{Harness: "chosen", Model: "selected"}, "chosen", "selected"},
		{"settings default", `{"source":"src","name":"root","launch_agent":{"harness":"","model":" selected "}}`, &engine.AgentChoice{Harness: "settings", Model: "selected"}, "settings", "selected"},
		{"workflow default", `{"source":"src","name":"with-default","launch_agent":{"model":"selected"}}`, &engine.AgentChoice{Harness: "workflow", Model: "selected"}, "workflow", "selected"},
		{"direct picker default", `{"source":"src","name":"with-default","harness":"direct","launch_agent":{"model":"selected"}}`, &engine.AgentChoice{Harness: "direct", Model: "selected"}, "direct", "selected"},
		{"blank model uses settings", `{"source":"src","name":"root","launch_agent":{"harness":"settings","model":" "}}`, &engine.AgentChoice{Harness: "settings"}, "settings", "settings-model"},
		{"blank model on nondefault", `{"source":"src","name":"root","launch_agent":{"harness":"chosen"}}`, &engine.AgentChoice{Harness: "chosen"}, "chosen", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := startRunPath(t, h, tc.body)
			run := waitForRun(t, h, path, func(r engine.Run) bool { return r.Status == engine.Succeeded })
			child := launchChildRun(t, h, run)
			for _, r := range []engine.Run{run, child} {
				if got := r.LaunchAgent; (got == nil) != (tc.wantLaunch == nil) || got != nil && *got != *tc.wantLaunch {
					t.Fatalf("%s launch choice = %+v, want %+v", r.ID, got, tc.wantLaunch)
				}
				if r.AgentOverride != nil {
					t.Fatalf("launch wrote a Continue override: %+v", r.AgentOverride)
				}
			}
			wantAgentAttempt(t, child, "work", tc.wantHarness, tc.wantModel)
		})
	}
}

func TestLaunchAgentReloadAndContinue(t *testing.T) {
	s := newServerWithWorkflows(t, map[string]string{"child": launchChild, "root": `
name: Root
steps:
  - {id: gate, type: handoff}
  - {id: mark, type: shell, run: touch stop-before-children}
  - {id: prepare, type: agent, harness: pinned, model: pinned-model, prompt: prepare}
  - {id: each, type: foreach, items: '["one"]', workflow: child}
  - {id: finish, type: agent, harness: pinned, model: pinned-model, prompt: finish}
`})
	h := s.Handler()
	cfg := telemetrySettings(t, h)
	cfg.Harnesses = map[string]config.Harness{
		"launch":   {Command: []string{"sh", "-c", `test ! -f stop-before-children && echo "launch:$1"`, "sh", "{{model}}"}},
		"continue": commandHarness("continue"),
		"pinned":   commandHarness("pinned"),
	}
	testAPI(t, h, "PUT", "/api/settings", cfg, 200)
	path := startRunPath(t, h, `{"source":"src","name":"root","launch_agent":{"harness":"launch","model":"selected"}}`)
	waitForRun(t, h, path, func(r engine.Run) bool { return r.Steps["gate"].Status == engine.Waiting })

	s.Engine.Close()
	openTestEngine(t, s)
	h = s.Handler()
	testAPI(t, h, "POST", path+"/steps/gate/approve", json.RawMessage(`{}`), 200)
	failed := waitForRun(t, h, path, func(r engine.Run) bool { return r.Status == engine.Failed })
	attempts := failed.Steps["prepare"].Attempts
	if len(attempts) != 1 || attempts[0].Status != engine.Failed || attempts[0].Harness != "launch" || attempts[0].Model != "selected" {
		t.Fatalf("prepare after restart: %+v", attempts)
	}

	testAPI(t, h, "POST", path+"/steps/prepare/rerun", json.RawMessage(`{"keep":true,"harness":"continue","model":"later","all":true}`), 200)
	run := waitForRun(t, h, path, func(r engine.Run) bool { return r.Status == engine.Succeeded })
	wantAgentAttempt(t, run, "prepare", "continue", "later")
	wantAgentAttempt(t, run, "finish", "continue", "later")
	child := launchChildRun(t, h, run)
	wantAgentAttempt(t, child, "work", "launch", "selected")
	launch := engine.AgentChoice{Harness: "launch", Model: "selected"}
	if run.LaunchAgent == nil || *run.LaunchAgent != launch || child.LaunchAgent == nil || *child.LaunchAgent != launch {
		t.Fatalf("launch choice changed: parent %+v, child %+v", run.LaunchAgent, child.LaunchAgent)
	}
	if run.AgentOverride == nil || *run.AgentOverride != (engine.AgentChoice{Harness: "continue", Model: "later"}) || child.AgentOverride != nil {
		t.Fatalf("Continue override scope: parent %+v, child %+v", run.AgentOverride, child.AgentOverride)
	}
}

func startRunPath(t *testing.T, h http.Handler, body string) string {
	t.Helper()
	started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/runs", json.RawMessage(body), 200))
	return "/api/runs/" + started.ID
}

func launchChildRun(t *testing.T, h http.Handler, parent engine.Run) engine.Run {
	t.Helper()
	children := parent.Steps["each"].Children
	if len(children) != 1 || children[0].Status != engine.Succeeded || children[0].RunID == "" {
		t.Fatalf("expected one completed child: %+v", children)
	}
	return decodeAPI[engine.Run](t, testAPI(t, h, "GET", "/api/runs/"+children[0].RunID, nil, 200))
}

func wantAgentAttempt(t *testing.T, r engine.Run, step, harnessName, model string) {
	t.Helper()
	attempts := r.Steps[step].Attempts
	if len(attempts) == 0 {
		t.Fatalf("%s: no attempts for %s", r.ID, step)
	}
	a := attempts[len(attempts)-1]
	if a.Status != engine.Succeeded || a.Harness != harnessName || a.Model != model || a.Output != harnessName+":"+model {
		t.Fatalf("%s/%s: attempt %+v, want %s/%q and matching command output", r.ID, step, a, harnessName, model)
	}
}

func TestTakeOverThroughAPI(t *testing.T) {
	h, _ := newServer(t)
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	put := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A Pi that records a session, and terminals that record what they were asked to open.
	put("pi", `cat >/dev/null
echo '{"type":"session","id":"s1"}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop"}}'`)
	put(opener(), `for f; do :; done; [ ! -f "$f" ] || cat "$f" > '`+log+`'`)
	put("herdr-app", `[ "$1" = ls ] && echo '{"spaces":[]}' || echo "$2 $3" > '`+log+`'`)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "workflows"), 0o755)
	os.WriteFile(filepath.Join(src, "workflows", "a.yaml"), []byte(`
name: A
steps:
  - {id: work, name: Write it, type: agent, harness: pi, prompt: go}
  - {id: plain, type: agent, harness: other, prompt: go}
`), 0o644)
	testAPI(t, h, "POST", "/api/sources", map[string]any{"name": "agents", "path": src}, 200)
	cfg := telemetrySettings(t, h)
	cfg.Harnesses = map[string]config.Harness{"other": {Command: []string{"echo", "hi"}}}
	testAPI(t, h, "PUT", "/api/settings", cfg, 200)
	started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/runs", map[string]string{"source": "agents", "name": "a"}, 200))
	waitForRun(t, h, "/api/runs/"+started.ID, func(r engine.Run) bool { return r.Status == engine.Succeeded })
	path := "/api/runs/" + started.ID + "/open"
	take := func(step string, attempt int) map[string]any {
		return map[string]any{"target": "terminal", "step": step, "attempt": attempt}
	}

	testAPI(t, h, "POST", path, take("plain", 0), 400) // a command records no session
	testAPI(t, h, "POST", path, take("nope", 0), 404)
	testAPI(t, h, "POST", path, take("work", 5), 404)

	testAPI(t, h, "POST", path, take("work", 0), 200)
	got, _ := os.ReadFile(log)
	if !strings.Contains(string(got), "exec 'pi' '--session' 's1'\n") {
		t.Errorf("system terminal ran %q", got)
	}

	cfg.Terminal = config.TerminalHerdr
	testAPI(t, h, "PUT", "/api/settings", cfg, 200)
	testAPI(t, h, "POST", path, take("work", 0), 200)
	got, _ = os.ReadFile(log)
	if !strings.HasPrefix(string(got), "space.new ") || !strings.Contains(string(got), `"argv":["pi","--session","s1"]`) || !strings.Contains(string(got), `"tab":"Take over · Write it"`) {
		t.Errorf("Herdr was asked %q", got)
	}
}

func TestPinRun(t *testing.T) {
	h, _ := newServer(t)
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "workflows"), 0o755)
	os.WriteFile(filepath.Join(src, "workflows", "a.yaml"), []byte(`
name: A
steps:
  - {id: ok, type: shell, run: echo hi}
`), 0o644)
	testAPI(t, h, "POST", "/api/sources", map[string]any{"name": "pins", "path": src}, 200)
	started := decodeAPI[struct{ ID string }](t, testAPI(t, h, "POST", "/api/runs", map[string]string{"source": "pins", "name": "a"}, 200))
	waitForRun(t, h, "/api/runs/"+started.ID, func(r engine.Run) bool { return r.Status == engine.Succeeded })

	testAPI(t, h, "POST", "/api/runs/missing/pin", map[string]bool{"pinned": true}, 404)

	testAPI(t, h, "POST", "/api/runs/"+started.ID+"/pin", map[string]bool{"pinned": true}, 200)
	if r := decodeAPI[engine.Run](t, testAPI(t, h, "GET", "/api/runs/"+started.ID, nil, 200)); !r.Pinned {
		t.Fatalf("GET run pinned = false, want true")
	}
	if list := decodeAPI[[]engine.Summary](t, testAPI(t, h, "GET", "/api/runs", nil, 200)); len(list) != 1 || !list[0].Pinned {
		t.Fatalf("GET runs = %+v, want pinned=true", list)
	}

	testAPI(t, h, "POST", "/api/runs/"+started.ID+"/pin", map[string]bool{"pinned": false}, 200)
	if r := decodeAPI[engine.Run](t, testAPI(t, h, "GET", "/api/runs/"+started.ID, nil, 200)); r.Pinned {
		t.Fatalf("GET run pinned = true, want false")
	}
	if list := decodeAPI[[]engine.Summary](t, testAPI(t, h, "GET", "/api/runs", nil, 200)); len(list) != 1 || list[0].Pinned {
		t.Fatalf("GET runs = %+v, want pinned=false", list)
	}
}
