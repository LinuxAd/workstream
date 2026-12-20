package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/LinuxAd/multi-tasker/internal/config"
	"github.com/LinuxAd/multi-tasker/internal/engine"
	"github.com/LinuxAd/multi-tasker/internal/library"
)

func newServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	home := t.TempDir()
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "workflows"), 0o755)
	os.WriteFile(filepath.Join(src, "workflows", "t.yaml"), []byte(`
name: T
inputs: [{id: what, required: true}]
steps:
  - {id: make, type: shell, run: 'echo "$INPUT_WHAT" > out.md'}
  - {id: ok, type: handoff, show: [out.md]}
`), 0o644)
	cfg, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Config: cfg, Library: &library.Library{Config: cfg}, Hub: NewHub(), Port: 4400,
		Dist: fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}}}
	if err := s.Library.Add(config.Source{Name: "src", Path: src}); err != nil {
		t.Fatal(err)
	}
	s.Engine, err = engine.New(engine.Options{Dir: filepath.Join(home, "runs"), Harness: s.Harness, ResolveAgent: s.ResolveAgent,
		MaxParallel: func() int { return 1 }, OnUpdate: s.Hub.Publish, Notify: func(engine.Summary, string) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Engine.Close)
	return s.Handler(), home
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

func TestHarnessChosenAtStart(t *testing.T) {
	h, _ := newServer(t)
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "workflows"), 0o755)
	os.WriteFile(filepath.Join(src, "workflows", "a.yaml"), []byte(`
name: A
defaults: {harness: one}
steps:
  - {id: plain, type: agent, prompt: go}
  - {id: named, type: agent, harness: one, prompt: go}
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
	var started struct{ ID string }
	json.Unmarshal(do(h, "POST", "/api/runs", `{"source":"agents","name":"a","harness":"two"}`).Body.Bytes(), &started)
	var run struct {
		Status string
		Steps  map[string]struct{ Output string }
	}
	for end := time.Now().Add(5 * time.Second); run.Status != "succeeded"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%+v", run)
		}
		json.Unmarshal(do(h, "GET", "/api/runs/"+started.ID, "").Body.Bytes(), &run)
	}
	if run.Steps["plain"].Output != "from two" || run.Steps["named"].Output != "from one" {
		t.Errorf("outputs = %+v", run.Steps)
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
	var before engine.Run
	json.Unmarshal(do(h, "GET", "/api/runs/"+id, "").Body.Bytes(), &before)
	if len(before.Steps["work"].Attempts) != 1 || before.Steps["work"].Status != engine.Failed {
		t.Fatalf("invalid choice reset the step: %+v", before.Steps["work"])
	}
	if w := do(h, "POST", base, `{"keep":true,"harness":"two","model":"chosen","all":true}`); w.Code != 200 {
		t.Fatal(w.Body)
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
