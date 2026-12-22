package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/engine"
)

func mustGetRun(t *testing.T, s *Server, id string) engine.Run {
	t.Helper()
	b, err := s.Engine.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	var r engine.Run
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestScheduleCreatePersistRedactsAndDelete(t *testing.T) {
	s, home := newTestServer(t)
	now := time.Date(2026, 5, 1, 8, 30, 0, 0, time.Local)
	s.scheduleClock = func() time.Time { return now }
	h := s.Handler()

	w := do(h, "POST", "/api/schedules", `{"source":"src","name":"t","title":"Morning check","inputs":{"what":"secret-input"},"repo":"/tmp/example","in_place":true,"kind":"daily","time":"09:00"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create daily: %d %s", w.Code, w.Body.String())
	}
	for _, hidden := range []string{"secret-input", "/tmp/example", `"inputs"`, `"repo"`, `"project"`, `"in_place"`, `"harness"`, `"model"`, `"launch_agent"`, `"budget_usd"`} {
		if strings.Contains(w.Body.String(), hidden) {
			t.Fatalf("POST leaked %s: %s", hidden, w.Body.String())
		}
	}
	var created scheduleView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	wantNext := time.Date(2026, 5, 1, 9, 0, 0, 0, time.Local)
	if !created.Yolo || !created.Enabled || created.Kind != "daily" || created.Time != "09:00" || created.NextRunAt == nil || !created.NextRunAt.Equal(wantNext) {
		t.Fatalf("unexpected schedule: %+v", created)
	}

	// Reload from disk with a new Server; GET must also redact launch options.
	s2 := &Server{Config: s.Config, Library: s.Library, Hub: NewHub(), Port: 4400, Telemetry: s.Telemetry}
	w = do(s2.Handler(), "GET", "/api/schedules", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list after reload: %d %s", w.Code, w.Body.String())
	}
	for _, hidden := range []string{"secret-input", "/tmp/example", `"inputs"`, `"repo"`, `"project"`, `"in_place"`, `"harness"`, `"model"`, `"launch_agent"`, `"budget_usd"`} {
		if strings.Contains(w.Body.String(), hidden) {
			t.Fatalf("GET leaked %s: %s", hidden, w.Body.String())
		}
	}
	var list []scheduleView
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("reloaded schedules = %+v", list)
	}
	if _, err := os.Stat(filepath.Join(home, "schedules.json")); err != nil {
		t.Fatalf("schedules.json missing: %v", err)
	}

	if w := do(h, "DELETE", "/api/schedules/"+created.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "DELETE", "/api/schedules/"+created.ID, ""); w.Code != http.StatusNotFound {
		t.Fatalf("delete missing: %d %s", w.Code, w.Body.String())
	}
}

func TestScheduleValidation(t *testing.T) {
	s, _ := newTestServer(t)
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.Local)
	s.scheduleClock = func() time.Time { return now }
	h := s.Handler()

	cases := []struct {
		name string
		body string
	}{
		{"explicit yolo false", `{"source":"src","name":"t","inputs":{"what":"hi"},"yolo":false,"kind":"daily","time":"11:00"}`},
		{"missing required input", `{"source":"src","name":"t","kind":"daily","time":"11:00"}`},
		{"weekly unsupported", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"weekly","time":"11:00"}`},
		{"bad kind", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"hourly"}`},
		{"bad time", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"daily","time":"9:00"}`},
		{"past once", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"once","run_at":"` + now.Add(-time.Hour).Format(time.RFC3339) + `"}`},
		{"missing run_at", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"once"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := do(h, "POST", "/api/schedules", tc.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("got %d %s, want 400", w.Code, w.Body.String())
			}
		})
	}
}

func TestScheduleFiresYoloAndAdvances(t *testing.T) {
	s, home := newTestServer(t)
	start := time.Date(2026, 5, 1, 8, 30, 0, 0, time.Local)
	s.scheduleClock = func() time.Time { return start }
	h := s.Handler()

	w := do(h, "POST", "/api/schedules", `{"source":"src","name":"t","title":"Daily task","inputs":{"what":"daily-val"},"kind":"daily","time":"09:00"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create daily: %d %s", w.Code, w.Body.String())
	}
	var daily scheduleView
	if err := json.Unmarshal(w.Body.Bytes(), &daily); err != nil {
		t.Fatal(err)
	}

	onceAt := start.Add(15 * time.Minute).Format(time.RFC3339)
	w = do(h, "POST", "/api/schedules", `{"source":"src","name":"t","title":"Once task","inputs":{"what":"once-val"},"kind":"once","run_at":"`+onceAt+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create once: %d %s", w.Code, w.Body.String())
	}
	var once scheduleView
	if err := json.Unmarshal(w.Body.Bytes(), &once); err != nil {
		t.Fatal(err)
	}

	// Tamper with schedules.json to flip yolo to false; firing must still run in yolo mode.
	path := filepath.Join(home, "schedules.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(b), `"yolo": true`, `"yolo": false`)), 0o600); err != nil {
		t.Fatal(err)
	}

	fireAt := time.Date(2026, 5, 3, 10, 0, 0, 0, time.Local)
	s.runDueSchedules(fireAt)

	runs := s.Engine.List()
	if len(runs) != 2 {
		t.Fatalf("got %d runs, want 2: %+v", len(runs), runs)
	}
	for _, sum := range runs {
		if r := mustGetRun(t, s, sum.ID); !r.Yolo {
			t.Fatalf("scheduled run %s did not start in yolo mode", r.ID)
		}
	}

	w = do(h, "GET", "/api/schedules", "")
	var list []scheduleView
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	byID := map[string]scheduleView{}
	for _, sc := range list {
		byID[sc.ID] = sc
	}

	gotDaily := byID[daily.ID]
	wantNext := time.Date(2026, 5, 4, 9, 0, 0, 0, time.Local)
	if !gotDaily.Enabled || gotDaily.NextRunAt == nil || !gotDaily.NextRunAt.Equal(wantNext) || gotDaily.LastError != "" {
		t.Fatalf("daily after fire: %+v, want next %v", gotDaily, wantNext)
	}
	if r := mustGetRun(t, s, gotDaily.LastRunID); !r.Yolo || r.Inputs["what"] != "daily-val" {
		t.Fatalf("daily run mismatch: yolo=%v inputs=%v", r.Yolo, r.Inputs)
	}

	gotOnce := byID[once.ID]
	if gotOnce.Enabled || gotOnce.NextRunAt != nil || gotOnce.LastError != "" {
		t.Fatalf("once after fire: %+v", gotOnce)
	}
	if r := mustGetRun(t, s, gotOnce.LastRunID); !r.Yolo || r.Inputs["what"] != "once-val" {
		t.Fatalf("once run mismatch: yolo=%v inputs=%v", r.Yolo, r.Inputs)
	}

	// Running again at the same timestamp must not fire either schedule twice.
	s.runDueSchedules(fireAt)
	if len(s.Engine.List()) != 2 {
		t.Fatalf("duplicate run fired: %+v", s.Engine.List())
	}
}

func TestScheduleRecordsLaunchError(t *testing.T) {
	s, _ := newTestServer(t)
	now := time.Date(2026, 5, 1, 8, 30, 0, 0, time.Local)
	s.scheduleClock = func() time.Time { return now }
	h := s.Handler()

	onceAt := now.Add(30 * time.Minute).Format(time.RFC3339)
	w := do(h, "POST", "/api/schedules", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"once","run_at":"`+onceAt+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if err := s.Library.Delete("src", "t"); err != nil {
		t.Fatal(err)
	}

	s.runDueSchedules(now.Add(2 * time.Hour))

	w = do(h, "GET", "/api/schedules", "")
	var list []scheduleView
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].LastError == "" || list[0].Enabled || list[0].NextRunAt != nil {
		t.Fatalf("expected recorded error and disabled once schedule: %+v", list)
	}
}
