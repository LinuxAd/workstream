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
	"strings"
	"time"

	"github.com/LinuxAd/workstream/internal/engine"
)

const (
	scheduleKindOnce  = "once"
	scheduleKindDaily = "daily"
)

// Schedule persists an unattended workflow run. It always runs in yolo mode.
type Schedule struct {
	ID        string     `json:"id"`
	Run       runRequest `json:"run"`
	Kind      string     `json:"kind"`
	Time      string     `json:"time,omitempty"`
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
	Time      string     `json:"time,omitempty"`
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
		Time:      sc.Time,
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
	Time  string     `json:"time"`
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
	case scheduleKindDaily:
		hh, mm, norm, err := parseClockTime(in.Time)
		if err != nil {
			return nil, err
		}
		sc.Time = norm
		next := nextDaily(hh, mm, now)
		sc.NextRunAt = &next
	default:
		return nil, errors.New("Schedule kind must be once or daily")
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
	type pending struct {
		id  string
		req runRequest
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
		req := sc.Run
		req.Yolo = true
		due = append(due, pending{id: sc.ID, req: req})
		last := now
		sc.LastRunAt = &last
		sc.LastError = ""
		if sc.Kind == scheduleKindOnce {
			sc.Enabled = false
			sc.NextRunAt = nil
			continue
		}
		hh, mm, _, err := parseClockTime(sc.Time)
		if err != nil {
			sc.Enabled = false
			sc.NextRunAt = nil
			sc.LastError = err.Error()
			continue
		}
		next := nextDaily(hh, mm, now)
		sc.NextRunAt = &next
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
		runID, err := s.launchRun(item.req)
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
		list[i].Run.Yolo = true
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

func parseClockTime(s string) (int, int, string, error) {
	s = strings.TrimSpace(s)
	if len(s) != 5 {
		return 0, 0, "", errors.New("Choose a time in HH:MM format")
	}
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, "", errors.New("Choose a time in HH:MM format")
	}
	return t.Hour(), t.Minute(), s, nil
}

func nextDaily(hh, mm int, after time.Time) time.Time {
	y, m, d := after.Date()
	cand := time.Date(y, m, d, hh, mm, 0, 0, after.Location())
	if !cand.After(after) {
		cand = time.Date(y, m, d+1, hh, mm, 0, 0, after.Location())
	}
	return cand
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
