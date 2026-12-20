package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/LinuxAd/multi-tasker/internal/harness"
)

// WatchStep mirrors saved events into a terminal. It follows the same step
// across attempts and across Workstream restarts, until closed or deleted.
func WatchStep(out io.Writer, dir, id string) error {
	w := stepWatch{out: out, dir: dir, id: id}
	fmt.Fprintf(out, "Workstream · %s\n", terminalText(id))
	for {
		if err := w.refresh(); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				fmt.Fprintln(out, "Run no longer available.")
				return nil
			}
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

type stepWatch struct {
	out         io.Writer
	dir, id     string
	snapshot    os.FileInfo
	attempts    int
	status      string
	shownStatus string
	attempt     int
	offset      int64
	heading     bool
}

func (w *stepWatch) refresh() error {
	f, err := os.Open(filepath.Join(w.dir, "run.json"))
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	// The engine atomically replaces the snapshot when state changes.
	if w.snapshot == nil || !os.SameFile(w.snapshot, info) || !w.snapshot.ModTime().Equal(info.ModTime()) {
		var snap struct {
			Steps map[string]struct {
				Status   Status
				Error    string
				Question string
				Attempts []json.RawMessage
			}
		}
		if err := json.NewDecoder(f).Decode(&snap); err != nil {
			return err
		}
		step, ok := snap.Steps[w.id]
		if !ok {
			return fmt.Errorf("unknown step %q", w.id)
		}
		w.attempts = len(step.Attempts)
		w.status = string(step.Status)
		for _, message := range []string{step.Error, step.Question} {
			if message != "" {
				w.status += ": " + message
			}
		}
		w.snapshot = info
	}
	for w.attempt < w.attempts {
		if !w.heading {
			fmt.Fprintf(w.out, "\n--- Attempt %d ---\n", w.attempt+1)
			w.heading = true
		}
		if err := w.readEvents(); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if w.attempt+1 == w.attempts {
			break
		}
		w.attempt++
		w.offset, w.heading = 0, false
	}
	if w.status != w.shownStatus {
		fmt.Fprintf(w.out, "[Workstream] %s\n", terminalText(w.status))
		w.shownStatus = w.status
	}
	return nil
}

func (w *stepWatch) readEvents() error {
	f, err := os.Open(eventPath(w.dir, w.id, w.attempt))
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(w.offset, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			return nil // keep the offset at the start of any partial line
		}
		if err != nil {
			return err
		}
		w.offset += int64(len(line))
		var ev harness.Event
		if json.Unmarshal(line, &ev) != nil || ev.Kind == harness.KindSession {
			continue
		}
		if ev.Kind != harness.KindText {
			label := ev.Kind
			if ev.Tool != "" {
				label += ": " + ev.Tool
			}
			fmt.Fprintf(w.out, "[%s] ", terminalText(label))
		}
		fmt.Fprintln(w.out, terminalText(ev.Text))
		if ev.Detail != "" {
			fmt.Fprintln(w.out, terminalText(ev.Detail))
		}
	}
}

// Output is data, not terminal instructions (for example OSC clipboard writes).
func terminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}
