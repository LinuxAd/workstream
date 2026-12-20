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
	s.Engine, err = engine.New(engine.Options{Dir: filepath.Join(home, "runs"), Harness: s.Harness,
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
