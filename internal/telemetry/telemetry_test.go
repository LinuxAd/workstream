package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LinuxAd/multi-tasker/internal/workflow"
)

func TestCloseWithoutRecordingLeavesDiskUntouched(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		enabled bool
	}{
		{name: "default off, no file"},
		{name: "enabled but unused", enabled: true},
		{name: "existing file", content: `{"version":1,"starts":{},"counts":{"action/approve":1}}`},
		{name: "newer version", content: `{"version":2,"different_schema":true}`},
		{name: "unreadable data", content: `not JSON`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "telemetry.json")
			if tc.content != "" {
				if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s := Open(home, tc.enabled)
			if !tc.enabled {
				s.Count("action/approve")
			}
			s.Close()
			s.Close() // safe to call more than once
			b, err := os.ReadFile(path)
			if tc.content == "" {
				if !os.IsNotExist(err) {
					t.Fatalf("expected no telemetry file, got %q, %v", b, err)
				}
			} else if err != nil || string(b) != tc.content {
				t.Fatalf("telemetry file changed: %q, %v", b, err)
			}
		})
	}
}

func TestConsentPrivacyPersistenceAndClear(t *testing.T) {
	home := t.TempDir()
	s := Open(home, false)
	s.Count("action/approve")
	if len(s.Snapshot().Counts) != 0 {
		t.Fatal("collected without consent")
	}
	s.SetEnabled(true)
	w := &workflow.Workflow{Name: "secret-name", Steps: []workflow.Step{{ID: "secret-id", Type: workflow.TypeShell, Run: "secret-prompt"}, {Type: workflow.TypeHandoff, Needs: []string{"secret-id"}}}}
	s.Start(false, "scratch", w)
	s.Start(true, "repo", w)
	s.Count("action/approve")
	s.Count("secret-counter")
	if err := s.Missing("secret-text"); err == nil {
		t.Fatal("accepted free text")
	}
	if err := s.Missing("other"); err != nil {
		t.Fatal(err)
	}
	s.SetEnabled(false)
	s.Count("action/approve")
	s.Close()
	b, err := os.ReadFile(filepath.Join(home, "telemetry.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secret") {
		t.Fatal(string(b))
	}
	st, _ := os.Stat(filepath.Join(home, "telemetry.json"))
	if st.Mode().Perm() != 0600 {
		t.Fatal(st.Mode())
	}
	s = Open(home, false)
	if s.Snapshot().Counts["action/approve"] != 1 || len(s.Snapshot().Starts) != 2 {
		t.Fatal(s.Snapshot())
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = Open(home, true)
	defer s.Close()
	if len(s.Snapshot().Counts) != 0 || len(s.Snapshot().Starts) != 0 {
		t.Fatal(s.Snapshot())
	}
}

func TestClearConcurrentWrites(t *testing.T) {
	s := Open(t.TempDir(), true)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				s.Count("action/rerun")
			}
		}()
	}
	s.SetEnabled(false)
	wg.Wait()
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	b, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	var d Data
	if err = json.Unmarshal(b, &d); err != nil || len(d.Counts) != 0 {
		t.Fatalf("%s %v", b, err)
	}
}

func TestWriterFailureDoesNotStopRecording(t *testing.T) {
	s := Open(filepath.Join(t.TempDir(), "missing"), true)
	s.Count("check/retry")
	if s.Snapshot().Counts["check/retry"] != 1 {
		t.Fatal("lost counter")
	}
	if s.Clear() == nil {
		t.Fatal("clear should report failure")
	}
	s.Close()
}
