package server

import (
	"encoding/json"
	"net/http"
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
