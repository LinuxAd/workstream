package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LinuxAd/workstream/internal/harness"
)

func TestClaudeUsageEndpoint(t *testing.T) {
	s, _ := newTestServer(t)
	h := s.Handler()

	rec := do(h, http.MethodGet, "/api/claude/usage", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/claude/usage status %d: %s", rec.Code, rec.Body.String())
	}
	var empty struct {
		Installed bool                 `json:"installed"`
		Usage     *harness.ClaudeUsage `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	if empty.Usage != nil {
		t.Fatalf("expected nil usage before any event, got %+v", empty.Usage)
	}

	s.recordClaudeUsage(harness.ClaudeUsage{
		Status:   "allowed",
		FiveHour: &harness.ClaudeLimitWindow{Utilization: 0.42, ResetsAt: 1798000000},
		SevenDay: &harness.ClaudeLimitWindow{Utilization: 0.18, ResetsAt: 1798500000},
	})

	rec = do(h, http.MethodGet, "/api/claude/usage", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/claude/usage status %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Usage *harness.ClaudeUsage `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Usage == nil || got.Usage.FiveHour == nil || got.Usage.FiveHour.Utilization != 0.42 {
		t.Fatalf("unexpected usage response: %+v", got.Usage)
	}
}

func TestCheckClaudeUsage(t *testing.T) {
	event := `{"type":"rate_limit_event","rate_limit_info":{"status":"%s","rateLimitType":"five_hour","unifiedWindows":{"five_hour":{"utilization":%s,"resetsAt":1798000000}}}}`
	ok := `{"type":"result","subtype":"success","result":"ok"}`
	refused := `{"type":"result","subtype":"success","is_error":true,"result":"You've hit your limit"}`
	for _, tt := range []struct {
		name, output string
		code         int
		want         string
	}{
		{"reported", fmt.Sprintf(event, "allowed", "0.42") + "\n" + ok, 200, `"utilization":0.42`},
		{"at the limit", fmt.Sprintf(event, "rejected", "1") + "\n" + refused, 200, `"status":"rejected"`},
		{"not reported", ok, 400, "did not report its limits"},
		{"failed", refused, 400, "hit your limit"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newTestServer(t)
			bin := t.TempDir()
			script := "#!/bin/sh\ncat >/dev/null\ncat <<'END'\n" + tt.output + "\nEND\n"
			if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			w := do(s.Handler(), http.MethodPost, "/api/claude/usage", "")
			if w.Code != tt.code || !strings.Contains(w.Body.String(), tt.want) {
				t.Errorf("got %d %s", w.Code, w.Body)
			}
		})
	}
}
