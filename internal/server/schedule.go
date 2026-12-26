package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

const (
	scheduleKindOnce = "once"
	scheduleKindCron = "cron"
)

// Schedule persists an unattended workflow run. It always runs in yolo mode.
type Schedule struct {
	ID        string     `json:"id"`
	Run       runRequest `json:"run"`
	Kind      string     `json:"kind"`
	Cron      string     `json:"cron,omitempty"`
	DailyTime string     `json:"time,omitempty"` // Legacy daily schedule.
	RunAt     *time.Time `json:"run_at,omitempty"`
	Enabled   bool       `json:"enabled"`
	CreatedAt time.Time  `json:"created_at"`
	NextRunAt *time.Time `json:"next_run_at,omitempty"`
	LastRunAt *time.Time `json:"last_run_at,omitempty"`
	LastRunID string     `json:"last_run_id,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// scheduleView omits workflow inputs and workspace options from API responses.
type scheduleView struct {
	ID        string     `json:"id"`
	Source    string     `json:"source"`
	Name      string     `json:"name"`
	Title     string     `json:"title,omitempty"`
	Yolo      bool       `json:"yolo"`
	Kind      string     `json:"kind"`
	Cron      string     `json:"cron,omitempty"`
	RunAt     *time.Time `json:"run_at,omitempty"`
	Enabled   bool       `json:"enabled"`
	NextRunAt *time.Time `json:"next_run_at,omitempty"`
	LastRunAt *time.Time `json:"last_run_at,omitempty"`
	LastRunID string     `json:"last_run_id,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

func (sc Schedule) view() scheduleView {
	return scheduleView{
		ID:        sc.ID,
		Source:    sc.Run.Source,
		Name:      sc.Run.Name,
		Title:     sc.Run.Title,
		Yolo:      true,
		Kind:      sc.Kind,
		Cron:      sc.Cron,
		RunAt:     sc.RunAt,
		Enabled:   sc.Enabled,
		NextRunAt: sc.NextRunAt,
		LastRunAt: sc.LastRunAt,
		LastRunID: sc.LastRunID,
		LastError: sc.LastError,
	}
}

type scheduleRequest struct {
	runRequest
	Yolo  *bool      `json:"yolo"`
	Kind  string     `json:"kind"`
	Cron  string     `json:"cron"`
	RunAt *time.Time `json:"run_at"`
}

func (s *Server) schedulesPath() string {
	return filepath.Join(s.Config.Home, "schedules.json")
}

func (s *Server) scheduleNow() time.Time {
	if s.scheduleClock != nil {
		return s.scheduleClock()
	}
	return time.Now()
}

// StartScheduler launches due scheduled runs on startup and every 15 seconds.
func (s *Server) StartScheduler(ctx context.Context) {
	go func() {
		s.runDueSchedules(s.scheduleNow())
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				s.runDueSchedules(now)
			}
		}
	}()
}

func (s *Server) listSchedules(*http.Request) (any, error) {
	s.schedulesMu.Lock()
	defer s.schedulesMu.Unlock()
	list, err := s.loadSchedulesLocked()
	if err != nil {
		return nil, err
	}
	sortSchedules(list)
	views := make([]scheduleView, len(list))
	for i, sc := range list {
		views[i] = sc.view()
	}
	return views, nil
}

func (s *Server) createSchedule(r *http.Request) (any, error) {
	in, err := body[scheduleRequest](r)
	if err != nil {
		return nil, err
	}
	if in.Yolo != nil && !*in.Yolo {
		return nil, errors.New("Scheduled runs must run in yolo mode")
	}
	in.runRequest.Yolo = true
	if _, err := s.prepareRun(in.runRequest); err != nil {
		return nil, err
	}
	now := s.scheduleNow()
	sc := Schedule{
		ID:        engine.NewID(),
		Run:       in.runRequest,
		Kind:      strings.ToLower(strings.TrimSpace(in.Kind)),
		Enabled:   true,
		CreatedAt: now,
	}
	switch sc.Kind {
	case scheduleKindOnce:
		if in.RunAt == nil || !in.RunAt.After(now) {
			return nil, errors.New("Choose a future time for a one-time schedule")
		}
		at := *in.RunAt
		sc.RunAt = &at
		next := at
		sc.NextRunAt = &next
	case scheduleKindCron:
		spec, norm, err := parseCron(in.Cron)
		if err != nil {
			return nil, err
		}
		next, err := spec.next(now)
		if err != nil {
			return nil, err
		}
		sc.Cron = norm
		sc.NextRunAt = &next
	default:
		return nil, errors.New("Schedule kind must be once or cron")
	}

	s.schedulesMu.Lock()
	defer s.schedulesMu.Unlock()
	list, err := s.loadSchedulesLocked()
	if err != nil {
		return nil, err
	}
	list = append(list, sc)
	if err := s.saveSchedulesLocked(list); err != nil {
		return nil, err
	}
	return sc.view(), nil
}

func (s *Server) deleteSchedule(r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.schedulesMu.Lock()
	defer s.schedulesMu.Unlock()
	list, err := s.loadSchedulesLocked()
	if err != nil {
		return nil, err
	}
	idx := slices.IndexFunc(list, func(sc Schedule) bool { return sc.ID == id })
	if idx < 0 {
		return nil, engine.ErrNotFound
	}
	if err := s.saveSchedulesLocked(slices.Delete(list, idx, idx+1)); err != nil {
		return nil, err
	}
	return nil, nil
}

func (s *Server) runDueSchedules(now time.Time) {
	// Held until each launch is recorded, so that a schedule's previous run is known.
	s.launchingMu.Lock()
	defer s.launchingMu.Unlock()

	type pending struct {
		id     string
		req    runRequest
		repeat bool
	}
	var due []pending

	s.schedulesMu.Lock()
	list, err := s.loadSchedulesLocked()
	if err != nil {
		s.schedulesMu.Unlock()
		log.Printf("could not load schedules: %v", err)
		return
	}
	changed := false
	for i := range list {
		sc := &list[i]
		if !sc.Enabled || sc.NextRunAt == nil || sc.NextRunAt.After(now) {
			continue
		}
		changed = true
		if sc.Kind == scheduleKindCron && s.unfinished(sc.LastRunID) {
			sc.LastError = fmt.Sprintf("Skipped the %s launch because the previous run has not finished", sc.NextRunAt.In(now.Location()).Format("15:04"))
		} else {
			req := sc.Run
			req.Yolo = true
			due = append(due, pending{id: sc.ID, req: req, repeat: sc.Kind == scheduleKindCron})
			last := now
			sc.LastRunAt = &last
			sc.LastError = ""
		}
		if sc.Kind == scheduleKindOnce {
			sc.Enabled = false
			sc.NextRunAt = nil
			continue
		}
		spec, _, err := parseCron(sc.Cron)
		if err == nil {
			var next time.Time
			next, err = spec.next(now)
			if err == nil {
				sc.NextRunAt = &next
			}
		}
		if err != nil {
			sc.Enabled = false
			sc.NextRunAt = nil
			sc.LastError = err.Error()
			continue
		}
	}
	if changed {
		if err := s.saveSchedulesLocked(list); err != nil {
			s.schedulesMu.Unlock()
			log.Printf("could not save schedules: %v", err)
			return
		}
	}
	s.schedulesMu.Unlock()

	for _, item := range due {
		runID, err := s.launchScheduled(item.req, item.repeat, now)
		s.schedulesMu.Lock()
		list, loadErr := s.loadSchedulesLocked()
		if loadErr != nil {
			s.schedulesMu.Unlock()
			log.Printf("could not reload schedules: %v", loadErr)
			continue
		}
		if idx := slices.IndexFunc(list, func(sc Schedule) bool { return sc.ID == item.id }); idx >= 0 {
			if err != nil {
				list[idx].LastError = err.Error()
			} else {
				list[idx].LastRunID = runID
				list[idx].LastError = ""
			}
			if saveErr := s.saveSchedulesLocked(list); saveErr != nil {
				log.Printf("could not save schedule result: %v", saveErr)
			}
		}
		s.schedulesMu.Unlock()
	}
}

func (s *Server) unfinished(runID string) bool {
	return slices.ContainsFunc(s.Engine.List(), func(r engine.Summary) bool {
		return r.ID == runID && (r.Status == engine.Pending || r.Status == engine.Running || r.Status == engine.Waiting)
	})
}

func (s *Server) launchScheduled(req runRequest, repeat bool, now time.Time) (string, error) {
	p, err := s.prepareRun(req)
	if err != nil {
		return "", err
	}
	if repeat && p.wf.Workspace == workflow.WorkspaceNew {
		if p.project, err = s.freeProjectName(p.project, now); err != nil {
			return "", err
		}
	}
	return s.launch(p)
}

// freeProjectName returns project's folder name, adding the date and then a
// number if earlier launches have used it.
func (s *Server) freeProjectName(project string, now time.Time) (string, error) {
	date := now.Format("-2006-01-02")
	suffix := ""
	for n := 1; ; n++ {
		name := slug(project, maxProjectName-len(suffix)) + suffix
		if free, err := workspace.Free(s.projectPath(name)); free || err != nil {
			return name, err
		}
		suffix = date
		if n > 1 {
			suffix = fmt.Sprintf("%s-%d", date, n)
		}
	}
}

func (s *Server) loadSchedulesLocked() ([]Schedule, error) {
	b, err := os.ReadFile(s.schedulesPath())
	if errors.Is(err, os.ErrNotExist) {
		return []Schedule{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Schedule
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("Could not read schedules.json: %w", err)
	}
	if list == nil {
		list = []Schedule{}
	}
	for i := range list {
		sc := &list[i]
		sc.Run.Yolo = true
		if sc.Kind == "daily" {
			if clock, err := time.Parse("15:04", sc.DailyTime); err == nil {
				sc.Kind = scheduleKindCron
				sc.Cron = fmt.Sprintf("%d %d * * *", clock.Minute(), clock.Hour())
				sc.DailyTime = ""
			}
		}
	}
	return list, nil
}

func (s *Server) saveSchedulesLocked(list []Schedule) error {
	path := s.schedulesPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".schedules-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

type cronSpec struct {
	minutes [60]bool
	hours   [24]bool
	dom     [32]bool
	months  [13]bool
	dow     [7]bool
	domWild bool
	dowWild bool
}

func parseCron(raw string) (cronSpec, string, error) {
	fields := strings.Fields(raw)
	if len(fields) != 5 {
		return cronSpec{}, "", errors.New("Enter a 5-field cron expression: minute hour day month weekday")
	}
	var spec cronSpec
	if err := parseCronField(fields[0], 0, 59, false, spec.minutes[:]); err != nil {
		return cronSpec{}, "", fmt.Errorf("Invalid minute field: %w", err)
	}
	if err := parseCronField(fields[1], 0, 23, false, spec.hours[:]); err != nil {
		return cronSpec{}, "", fmt.Errorf("Invalid hour field: %w", err)
	}
	if err := parseCronField(fields[2], 1, 31, false, spec.dom[:]); err != nil {
		return cronSpec{}, "", fmt.Errorf("Invalid day-of-month field: %w", err)
	}
	if err := parseCronField(fields[3], 1, 12, false, spec.months[:]); err != nil {
		return cronSpec{}, "", fmt.Errorf("Invalid month field: %w", err)
	}
	if err := parseCronField(fields[4], 0, 7, true, spec.dow[:]); err != nil {
		return cronSpec{}, "", fmt.Errorf("Invalid day-of-week field: %w", err)
	}
	spec.domWild = fields[2] == "*"
	spec.dowWild = fields[4] == "*"
	return spec, strings.Join(fields, " "), nil
}

func parseCronField(field string, minVal, maxVal int, wrapSeven bool, out []bool) error {
	for part := range strings.SplitSeq(field, ",") {
		if part == "" {
			return fmt.Errorf("%q is invalid", field)
		}
		base, stepStr, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			if strings.Contains(stepStr, "/") || stepStr == "" {
				return fmt.Errorf("%q is invalid", part)
			}
			var err error
			step, err = strconv.Atoi(stepStr)
			if err != nil || step < 1 {
				return fmt.Errorf("step in %q must be a positive integer", part)
			}
		}
		var start, end int
		switch {
		case base == "*":
			start, end = minVal, maxVal
		case strings.Contains(base, "-"):
			a, b, ok := strings.Cut(base, "-")
			if !ok || strings.Contains(b, "-") {
				return fmt.Errorf("%q is invalid", part)
			}
			var err error
			start, err = parseCronInt(a, minVal, maxVal)
			if err != nil {
				return err
			}
			end, err = parseCronInt(b, minVal, maxVal)
			if err != nil {
				return err
			}
			if start > end {
				return fmt.Errorf("range %q is out of order", base)
			}
		default:
			v, err := parseCronInt(base, minVal, maxVal)
			if err != nil {
				return err
			}
			start = v
			if hasStep {
				end = maxVal
			} else {
				end = v
			}
		}
		for v := start; v <= end; v += step {
			idx := v
			if wrapSeven && idx == 7 {
				idx = 0
			}
			out[idx] = true
		}
	}
	return nil
}

func parseCronInt(s string, minVal, maxVal int) (int, error) {
	v, err := strconv.Atoi(s)
	if err != nil || v < minVal || v > maxVal {
		return 0, fmt.Errorf("%q must be between %d and %d", s, minVal, maxVal)
	}
	return v, nil
}

func (c cronSpec) dayMatches(t time.Time) bool {
	domOK := c.dom[t.Day()]
	dowOK := c.dow[t.Weekday()]
	if c.domWild || c.dowWild {
		return domOK && dowOK
	}
	return domOK || dowOK
}

func (c cronSpec) next(after time.Time) (time.Time, error) {
	loc := after.Location()
	t := after.Truncate(time.Minute).Add(time.Minute).In(loc)
	// Leap days can be eight years apart when a century is not a leap year.
	limitYear := t.Year() + 8
	for t.Year() <= limitYear {
		if !c.months[t.Month()] {
			if cand := time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc); cand.After(t) {
				t = cand
			} else {
				t = t.Add(time.Minute)
			}
			continue
		}
		if !c.dayMatches(t) {
			if cand := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc); cand.After(t) {
				t = cand
			} else {
				t = t.Add(time.Minute)
			}
			continue
		}
		if !c.hours[t.Hour()] {
			if cand := time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc); cand.After(t) {
				t = cand
			} else {
				t = t.Add(time.Minute)
			}
			continue
		}
		if !c.minutes[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, errors.New("Cron expression never matches a valid date")
}

func sortSchedules(list []Schedule) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Enabled != b.Enabled {
			return a.Enabled
		}
		switch {
		case a.NextRunAt != nil && b.NextRunAt != nil:
			if !a.NextRunAt.Equal(*b.NextRunAt) {
				return a.NextRunAt.Before(*b.NextRunAt)
			}
		case a.NextRunAt != nil:
			return true
		case b.NextRunAt != nil:
			return false
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
}
