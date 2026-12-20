// Package telemetry keeps opt-in, local aggregate usage counters. It never stores
// workflow content or identifiers.
package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/LinuxAd/multi-tasker/internal/workflow"
)

// Data is the versioned export format. Keys are restricted to the dimensions
// below, including when loading a file written by an earlier process.
type Data struct {
	Version int               `json:"version"`
	Starts  map[string]uint64 `json:"starts"`
	Counts  map[string]uint64 `json:"counts"`
}

func empty() Data { return Data{Version: 1, Starts: map[string]uint64{}, Counts: map[string]uint64{}} }

var allowed = map[string]bool{
	"outcome/root/succeeded": true, "outcome/root/failed": true, "outcome/root/cancelled": true,
	"outcome/child/succeeded": true, "outcome/child/failed": true, "outcome/child/cancelled": true,
	"workflow/create": true, "workflow/edit": true,
	"draft/new/succeeded": true, "draft/new/invalid": true, "draft/new/failed": true,
	"draft/revise/succeeded": true, "draft/revise/invalid": true, "draft/revise/failed": true,
	"action/approve": true, "action/revise": true, "action/answer": true, "action/rerun": true,
	"check/retry":            true,
	"missing/scheduled_runs": true, "missing/reusable_steps": true, "missing/inputs_integrations": true, "missing/other": true,
}

func validStart(key string) bool {
	p := strings.Split(key, "/")
	if len(p) != 7 || (p[0] != "root" && p[0] != "child") || (p[1] != "new" && p[1] != "repo" && p[1] != "scratch" && p[1] != "other") || (p[6] != "branching" && p[6] != "linear") {
		return false
	}
	for _, v := range p[2:6] {
		if v != "0" && v != "1" && v != "2-3" && v != "4+" {
			return false
		}
	}
	return true
}

// Store coalesces writes into a single bounded notification. Disk I/O is never
// performed under mu, so recording a counter cannot wait for the disk.
type Store struct {
	mu       sync.Mutex
	ioMu     sync.Mutex
	path     string
	enabled  bool
	closed   bool
	data     Data
	dirty    chan struct{}
	done     chan struct{}
	finished chan struct{}
}

func Open(home string, enabled bool) *Store {
	s := &Store{path: filepath.Join(home, "telemetry.json"), enabled: enabled, data: empty(), dirty: make(chan struct{}, 1), done: make(chan struct{}), finished: make(chan struct{})}
	if f, err := os.Open(s.path); err == nil {
		var d Data
		err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&d)
		f.Close()
		if err == nil && d.Version == 1 {
			for k, v := range d.Starts {
				if validStart(k) {
					s.data.Starts[k] = v
				}
			}
			for k, v := range d.Counts {
				if allowed[k] {
					s.data.Counts[k] = v
				}
			}
		} else {
			log.Print("could not read local telemetry; starting with empty counters")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		log.Printf("could not read local telemetry: %v", err)
	}
	go s.writer()
	return s
}

func (s *Store) signal() {
	select {
	case s.dirty <- struct{}{}:
	default:
	}
}

// Count accepts only explicitly listed counter keys.
func (s *Store) Count(key string) {
	if s == nil || !allowed[key] {
		return
	}
	s.mu.Lock()
	if s.enabled && !s.closed {
		s.data.Counts[key]++
		s.signal()
	}
	s.mu.Unlock()
}

func bucket(n int) string {
	switch {
	case n == 0:
		return "0"
	case n == 1:
		return "1"
	case n <= 3:
		return "2-3"
	default:
		return "4+"
	}
}

// Start records only a coarse shape, never the workflow itself.
func (s *Store) Start(child bool, workspace string, w *workflow.Workflow) {
	if s == nil || w == nil {
		return
	}
	kind := "root"
	if child {
		kind = "child"
	}
	switch workspace {
	case "new", "repo", "scratch":
	default:
		workspace = "other"
	}
	var counts [4]int
	fanout := map[string]int{}
	roots := 0
	branch := false
	for _, step := range w.Steps {
		switch step.Type {
		case workflow.TypeAgent:
			counts[0]++
		case workflow.TypeShell:
			counts[1]++
		case workflow.TypeHandoff:
			counts[2]++
		case workflow.TypeForeach:
			counts[3]++
		}
		if len(step.Needs) == 0 {
			roots++
		}
		if len(step.Needs) > 1 {
			branch = true
		}
		for _, dep := range step.Needs {
			fanout[dep]++
			if fanout[dep] > 1 {
				branch = true
			}
		}
	}
	if roots > 1 {
		branch = true
	}
	shape := "linear"
	if branch {
		shape = "branching"
	}
	key := strings.Join([]string{kind, workspace, bucket(counts[0]), bucket(counts[1]), bucket(counts[2]), bucket(counts[3]), shape}, "/")
	s.mu.Lock()
	if s.enabled && !s.closed {
		s.data.Starts[key]++
		s.signal()
	}
	s.mu.Unlock()
}

func (s *Store) Snapshot() Data {
	if s == nil {
		return empty()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := empty()
	for k, v := range s.data.Starts {
		d.Starts[k] = v
	}
	for k, v := range s.data.Counts {
		d.Counts[k] = v
	}
	return d
}

// SetEnabled waits for any earlier write before changing consent. Existing
// data is retained; no queued snapshot can later undo a clear.
func (s *Store) SetEnabled(enabled bool) {
	if s == nil {
		return
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	s.mu.Lock()
	s.enabled = enabled
	s.mu.Unlock()
}

func (s *Store) Clear() error {
	if s == nil {
		return errors.New("telemetry unavailable")
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	s.mu.Lock()
	s.data = empty()
	s.mu.Unlock()
	return s.persist()
}

func (s *Store) persist() error {
	d := s.Snapshot()
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".telemetry-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0o600); err == nil {
		_, err = f.Write(b)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(name, s.path)
}

func (s *Store) flush() {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	if err := s.persist(); err != nil {
		log.Printf("could not save local telemetry: %v", err)
	}
}
func (s *Store) writer() {
	defer close(s.finished)
	for {
		select {
		case <-s.dirty:
			s.flush()
		case <-s.done:
			select {
			case <-s.dirty:
				s.flush()
			default:
			}
			return
		}
	}
}

// Close stops recording and waits for pending writes on orderly shutdown.
func (s *Store) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.done)
	}
	s.mu.Unlock()
	<-s.finished
}

// Missing records a fixed choice, never free text.
func (s *Store) Missing(choice string) error {
	key := "missing/" + choice
	if !allowed[key] {
		return fmt.Errorf("choose a listed option")
	}
	if s == nil {
		return errors.New("telemetry unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("telemetry unavailable")
	}
	if !s.enabled {
		return errors.New("Enable local telemetry first")
	}
	s.data.Counts[key]++
	s.signal()
	return nil
}
