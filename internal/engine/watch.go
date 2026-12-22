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

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
)

// WatchStep mirrors saved events into a terminal. It follows the same step
// across attempts and across Workstream restarts, until it succeeds, the
// terminal closes, or the run is deleted.
// base is the address of the app's page.
func WatchStep(out io.Writer, dir, id, base string) error {
	w := stepWatch{out: out, dir: dir, id: id, base: base}
	fmt.Fprintf(out, "Workstream · %s\n", TerminalText(id))
	for {
		if err := w.refresh(); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				fmt.Fprintln(out, "Run no longer available.")
				return nil
			}
			return err
		}
		if w.status == string(Succeeded) {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}

type stepWatch struct {
	out         io.Writer
	dir, id     string
	base        string // where the app's page is
	snapshot    os.FileInfo
	attempts    int
	status      string
	shownStatus string
	banner      string // what a waiting step asks of a person, with how to reply
	shownBanner string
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
		var run Run
		if err := json.NewDecoder(f).Decode(&run); err != nil {
			return err
		}
		step, ok := run.Steps[w.id]
		if !ok {
			return fmt.Errorf("unknown step %q", w.id)
		}
		w.attempts = len(step.Attempts)
		w.status = string(step.Status)
		w.banner = ""
		if step.Status == Waiting {
			// The banner says what it is waiting for.
			w.banner = banner(w.base, filepath.Base(w.dir), run.Workflow.Step(w.id), run.Ask(w.id))
		} else {
			for _, message := range []string{step.Error, step.Question} {
				if message != "" {
					w.status += ": " + message
				}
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
		fmt.Fprintf(w.out, "[Workstream] %s\n", TerminalText(w.status))
		w.shownStatus = w.status
	}
	// A new question or attempt is a new turn, even if the words are the same.
	if key := fmt.Sprintf("%d %s", w.attempts, w.banner); w.banner != "" && key != w.shownBanner {
		fmt.Fprint(w.out, w.banner)
		w.shownBanner = key
	}
	return nil
}

// orange is the colour of "your turn", used for nothing else.
const orange, plain = "\x1b[38;5;208m", "\x1b[0m"

// banner says what a waiting step needs and which commands answer it. The
// commands can be pasted as they are, apart from the quoted placeholder.
func banner(base, run string, def *workflow.Step, ask string) string {
	var b strings.Builder
	rule := orange + strings.Repeat("─", 40) + plain + "\n"
	b.WriteString("\n" + rule)
	agent := def.Type == workflow.TypeAgent
	need := "is waiting for you"
	if agent {
		need = "has a question"
	}
	fmt.Fprintf(&b, "%sYour turn:%s %s %s\n", orange, plain, def.ID, need)
	if ask != "" {
		fmt.Fprintf(&b, "\n%s\n", TerminalText(ask))
	}
	b.WriteString("\n")
	command := func(verb, placeholder string) {
		fmt.Fprintf(&b, "  workstream %s %s %s%s\n", verb, run, def.ID, placeholder)
	}
	if agent {
		command("answer", ` "..."`)
	} else {
		if len(def.Fields) > 0 {
			fmt.Fprintf(&b, "  %s\n", FormNotice(base, run))
		} else {
			command("approve", "")
		}
		if def.Revise != "" {
			command("revise", ` "..."`)
		}
	}
	b.WriteString(rule)
	return b.String()
}

// FormNotice says why a handoff with form fields cannot be approved from a
// terminal: the server would fill in defaults that nobody had seen.
func FormNotice(base, run string) string {
	return "This handoff has a form. Approve it on the page: " + strings.TrimRight(base, "/") + "/runs/" + run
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
			fmt.Fprintf(w.out, "[%s] ", TerminalText(label))
		}
		fmt.Fprintln(w.out, TerminalText(ev.Text))
		if ev.Detail != "" {
			fmt.Fprintln(w.out, TerminalText(ev.Detail))
		}
	}
}

// TerminalText strips control characters. Output is data, not terminal
// instructions (for example OSC clipboard writes).
func TerminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}
