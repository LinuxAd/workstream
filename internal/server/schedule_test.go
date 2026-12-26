package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/config"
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

	w := do(h, "POST", "/api/schedules", `{"source":"src","name":"t","title":"Morning check","inputs":{"what":"secret-input"},"repo":"/tmp/example","in_place":true,"kind":"cron","cron":"  0  9 * * *  "}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create cron: %d %s", w.Code, w.Body.String())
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
	if !created.Yolo || !created.Enabled || created.Kind != "cron" || created.Cron != "0 9 * * *" || created.NextRunAt == nil || !created.NextRunAt.Equal(wantNext) {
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

func TestScheduleLoadsLegacyDailyAsCron(t *testing.T) {
	s, _ := newTestServer(t)
	const stored = `[{"id":"legacy","kind":"daily","time":"09:05","enabled":true,"next_run_at":"2026-05-01T09:05:00Z"}]`
	if err := os.WriteFile(s.schedulesPath(), []byte(stored), 0o600); err != nil {
		t.Fatal(err)
	}
	w := do(s.Handler(), "GET", "/api/schedules", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	var schedules []scheduleView
	if err := json.Unmarshal(w.Body.Bytes(), &schedules); err != nil {
		t.Fatal(err)
	}
	wantNext := time.Date(2026, 5, 1, 9, 5, 0, 0, time.UTC)
	if len(schedules) != 1 || schedules[0].Kind != "cron" || schedules[0].Cron != "5 9 * * *" ||
		!schedules[0].Enabled || schedules[0].NextRunAt == nil || !schedules[0].NextRunAt.Equal(wantNext) {
		t.Fatalf("unexpected schedules: %s", w.Body.String())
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
		{"explicit yolo false", `{"source":"src","name":"t","inputs":{"what":"hi"},"yolo":false,"kind":"cron","cron":"0 11 * * *"}`},
		{"missing required input", `{"source":"src","name":"t","kind":"cron","cron":"0 11 * * *"}`},
		{"daily unsupported", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"daily","time":"11:00"}`},
		{"bad kind", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"hourly"}`},
		{"empty cron", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"cron","cron":"   "}`},
		{"wrong cron field count", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"cron","cron":"0 9 * *"}`},
		{"out of range cron field", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"cron","cron":"60 9 * * *"}`},
		{"zero cron step", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"cron","cron":"*/0 9 * * *"}`},
		{"reversed cron range", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"cron","cron":"0 9 * * 5-1"}`},
		{"impossible cron date", `{"source":"src","name":"t","inputs":{"what":"hi"},"kind":"cron","cron":"0 9 31 2 *"}`},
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

	w := do(h, "POST", "/api/schedules", `{"source":"src","name":"t","title":"Weekday task","inputs":{"what":"cron-val"},"kind":"cron","cron":"0 9 * * 1-5"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create cron: %d %s", w.Code, w.Body.String())
	}
	var recurring scheduleView
	if err := json.Unmarshal(w.Body.Bytes(), &recurring); err != nil {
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

	gotCron := byID[recurring.ID]
	// 2026-05-01 is Friday; firing on Sunday 2026-05-03 advances to Monday 2026-05-04 09:00.
	wantNext := time.Date(2026, 5, 4, 9, 0, 0, 0, time.Local)
	if !gotCron.Enabled || gotCron.NextRunAt == nil || !gotCron.NextRunAt.Equal(wantNext) || gotCron.LastError != "" {
		t.Fatalf("cron after fire: %+v, want next %v", gotCron, wantNext)
	}
	if r := mustGetRun(t, s, gotCron.LastRunID); !r.Yolo || r.Inputs["what"] != "cron-val" {
		t.Fatalf("cron run mismatch: yolo=%v inputs=%v", r.Yolo, r.Inputs)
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

func TestCronNext(t *testing.T) {
	loc := time.UTC
	cases := []struct {
		expr  string
		after time.Time
		want  time.Time
	}{
		{"*/15 * * * *", time.Date(2026, 5, 1, 8, 15, 0, 0, loc), time.Date(2026, 5, 1, 8, 30, 0, 0, loc)},
		{"5/20 * * * *", time.Date(2026, 5, 1, 8, 10, 0, 0, loc), time.Date(2026, 5, 1, 8, 25, 0, 0, loc)},
		{"0 9 * * 7", time.Date(2026, 5, 1, 10, 0, 0, 0, loc), time.Date(2026, 5, 3, 9, 0, 0, 0, loc)},
		{"0 9 10,20 * 1", time.Date(2026, 5, 1, 10, 0, 0, 0, loc), time.Date(2026, 5, 4, 9, 0, 0, 0, loc)},
		{"30 6 29 2 *", time.Date(2096, 2, 29, 6, 30, 0, 0, loc), time.Date(2104, 2, 29, 6, 30, 0, 0, loc)},
	}
	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			spec, _, err := parseCron(tc.expr)
			if err != nil {
				t.Fatalf("parse %q: %v", tc.expr, err)
			}
			got, err := spec.next(tc.after)
			if err != nil {
				t.Fatalf("next %q: %v", tc.expr, err)
			}
			if !got.Equal(tc.want) {
				t.Fatalf("next(%q, %v) = %v, want %v", tc.expr, tc.after, got, tc.want)
			}
		})
	}
}

func onlySchedule(t *testing.T, s *Server) scheduleView {
	t.Helper()
	list := decodeAPI[[]scheduleView](t, testAPI(t, s.Handler(), "GET", "/api/schedules", nil, 200))
	if len(list) != 1 {
		t.Fatalf("schedules = %+v, want one", list)
	}
	return list[0]
}

func finished(r engine.Run) bool { return r.Status == engine.Succeeded }

func TestScheduledNewProjects(t *testing.T) {
	s := newServerWithWorkflows(t, map[string]string{"n": "name: N\nworkspace: new\nsteps: [{id: a, type: shell, run: echo hi > out.md}]\n"})
	projects := t.TempDir()
	if err := s.Config.Update(func(c *config.Config) error { c.ProjectsDir = projects; return nil }); err != nil {
		t.Fatal(err)
	}
	day := func(d, hour int) time.Time { return time.Date(2026, 5, d, hour, 0, 0, 0, time.Local) }
	s.scheduleClock = func() time.Time { return day(1, 8) }
	h := s.Handler()
	long := strings.Repeat("a", 80)

	for _, tc := range []struct{ project, second, third, fourth string }{
		{"My report", "my-report-2026-05-02", "my-report-2026-05-02-2", "my-report-2026-05-02-3"},
		{long, long[:69] + "-2026-05-02", long[:67] + "-2026-05-02-2", long[:67] + "-2026-05-02-3"},
	} {
		created := decodeAPI[scheduleView](t, testAPI(t, h, "POST", "/api/schedules",
			map[string]any{"source": "src", "name": "n", "project": tc.project, "kind": "cron", "cron": "0 * * * *"}, 200))
		for i, at := range []time.Time{day(1, 9), day(2, 9), day(2, 10), day(2, 11)} {
			want := []string{slug(tc.project, 80), tc.second, tc.third, tc.fourth}[i]
			s.runDueSchedules(at)
			got := onlySchedule(t, s)
			if got.LastError != "" {
				t.Fatalf("launch %d: %s", i+1, got.LastError)
			}
			run := waitForRun(t, h, "/api/runs/"+got.LastRunID, finished)
			if run.Workspace.Path != filepath.Join(projects, want) {
				t.Errorf("launch %d used %s, want %s", i+1, run.Workspace.Path, want)
			}
		}
		testAPI(t, h, "DELETE", "/api/schedules/"+created.ID, nil, 200)
	}

	// Anything else still refuses a folder that is in use.
	before := dirNames(t, projects)
	testAPI(t, h, "POST", "/api/runs", map[string]any{"source": "src", "name": "n", "project": "My report"}, 400)
	testAPI(t, h, "POST", "/api/schedules", map[string]any{"source": "src", "name": "n", "project": "My report", "kind": "once", "run_at": day(3, 9)}, 200)
	s.runDueSchedules(day(3, 9))
	if got := onlySchedule(t, s); !strings.Contains(got.LastError, "already exists") {
		t.Errorf("one-time schedule: %+v", got)
	}
	if after := dirNames(t, projects); !slices.Equal(after, before) {
		t.Errorf("projects = %v, want %v", after, before)
	}
}

func TestCronSkipsWhilePreviousRunIsUnfinished(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	s := newServerWithWorkflows(t, map[string]string{"slow": "name: Slow\nsteps: [{id: a, type: shell, run: 'until [ -e \"" + gate + "\" ]; do sleep 0.02; done'}]\n"})
	at := func(hour int) time.Time { return time.Date(2026, 5, 1, hour, 0, 0, 0, time.Local) }
	s.scheduleClock = func() time.Time { return at(7) }
	h := s.Handler()
	testAPI(t, h, "POST", "/api/schedules", map[string]any{"source": "src", "name": "slow", "kind": "cron", "cron": "0 * * * *"}, 200)

	// Overlapping checks must not both launch.
	var wg sync.WaitGroup
	for _, now := range []time.Time{at(9).Add(time.Minute), at(9), at(8).Add(time.Minute), at(8)} {
		wg.Go(func() { s.runDueSchedules(now) })
	}
	wg.Wait()
	if runs := s.Engine.List(); len(runs) != 1 {
		t.Fatalf("%d runs at once, want 1", len(runs))
	}
	first := onlySchedule(t, s)

	s.runDueSchedules(at(10).Add(5 * time.Second))
	got := onlySchedule(t, s)
	if got.LastError != "Skipped the 10:00 launch because the previous run has not finished" {
		t.Errorf("message = %q", got.LastError)
	}
	if got.LastRunID != first.LastRunID || !got.LastRunAt.Equal(*first.LastRunAt) || !got.Enabled || !got.NextRunAt.Equal(at(11)) {
		t.Errorf("after a skip: %+v, was %+v", got, first)
	}

	write(t, gate, "")
	waitForRun(t, h, "/api/runs/"+first.LastRunID, finished)
	s.runDueSchedules(at(11))
	got = onlySchedule(t, s)
	if got.LastError != "" || got.LastRunID == first.LastRunID || !got.LastRunAt.Equal(at(11)) {
		t.Errorf("after the run finished: %+v", got)
	}

	waitForRun(t, h, "/api/runs/"+got.LastRunID, finished)
	testAPI(t, h, "DELETE", "/api/runs/"+got.LastRunID, nil, 200)
	s.runDueSchedules(at(12))
	if again := onlySchedule(t, s); again.LastError != "" || again.LastRunID == got.LastRunID {
		t.Errorf("after the run was deleted: %+v", again)
	}
}
