package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/config"
)

func TestMetrics(t *testing.T) {
	h, home := newServer(t)
	lines := `{"at":"2026-12-01T10:00:00Z","harness":"pi","model":"a\"b","workflow":"T","outcome":"held","cost_usd":0.25,"tokens":100,"seconds":2}
{"at":"2026-12-01T11:00:00Z","harness":"pi","model":"a\"b","workflow":"T","outcome":"failed","class":"limit","cost_usd":0.5,"tokens":50,"seconds":1.5}
{"at":"2026-12-01T12:00:00Z","harness":"claude","workflow":"T","outcome":"held","seconds":3}
`
	if err := os.WriteFile(filepath.Join(home, "scores.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	w := do(h, "GET", "/metrics", "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	for _, want := range []string{
		"# TYPE workstream_cost_usd_total counter\n",
		`workstream_cost_usd_total{harness="pi",model="a\"b",workflow="T"} 0.75` + "\n",
		`workstream_tokens_total{harness="pi",model="a\"b",workflow="T"} 150` + "\n",
		`workstream_attempt_seconds_total{harness="claude",model="default",workflow="T"} 3` + "\n",
		`workstream_attempts{harness="pi",model="a\"b",workflow="T",outcome="held"} 1` + "\n",
		`workstream_attempts{harness="claude",model="default",workflow="T",outcome="reworked"} 0` + "\n",
		`workstream_attempts{harness="pi",model="a\"b",workflow="T",outcome="failed"} 1` + "\n",
		`workstream_failures_total{harness="pi",model="a\"b",workflow="T",class="limit"} 1` + "\n",
		`workstream_runs{status="running"} 0` + "\n",
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("missing %q in\n%s", want, w.Body)
		}
	}
}

func TestMetricsToken(t *testing.T) {
	s := &Server{Port: 4400, LANHosts: []string{"192.168.1.10"}, LANPassword: "secret", MetricsToken: "token"}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, tt := range []struct {
		name, method, path, auth, host, token string
		want                                  int
	}{
		{"reads metrics", "GET", "/metrics", "Bearer token", "192.168.1.10:4400", "token", 200},
		{"wrong token", "GET", "/metrics", "Bearer wrong", "192.168.1.10:4400", "token", 401},
		{"no token sent", "GET", "/metrics", "", "192.168.1.10:4400", "token", 401},
		{"no token set", "GET", "/metrics", "Bearer ", "192.168.1.10:4400", "", 401},
		{"nothing else", "GET", "/api/runs", "Bearer token", "192.168.1.10:4400", "token", 401},
		{"no lookalike path", "GET", "/metrics/../api/runs", "Bearer token", "192.168.1.10:4400", "token", 401},
		{"only reads", "POST", "/metrics", "Bearer token", "192.168.1.10:4400", "token", 401},
		{"foreign host", "GET", "/metrics", "Bearer token", "evil.example:4400", "token", 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s.MetricsToken = tt.token
			w := do(s.guard(ok), tt.method, tt.path, "", func(r *http.Request) {
				r.RemoteAddr, r.Host = "192.168.1.20:1234", tt.host
				if tt.auth != "" {
					r.Header.Set("Authorization", tt.auth)
				}
			})
			if w.Code != tt.want {
				t.Errorf("got %d, want %d", w.Code, tt.want)
			}
		})
	}
}

func TestMetricsTokenStaysOutOfSettings(t *testing.T) {
	s, home := newTestServer(t)
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("metrics_token: hidden-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	s.Config = cfg
	h := s.Handler()
	if b := do(h, "GET", "/api/settings", "").Body.String(); strings.Contains(b, "hidden-token") {
		t.Error("settings expose the token")
	}
	if w := do(h, "PUT", "/api/settings", `{"projects_dir":"~/p","terminal":"system","default_harness":"claude","max_parallel":4,"max_parallel_free":2}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if cfg, err = config.Open(home); err != nil || cfg.Get().MetricsToken != "hidden-token" {
		t.Errorf("token not kept: %v", err)
	}
}
