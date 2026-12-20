// Package harness runs agent command-line programs and normalises what they report.
package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Event is one thing that happened during an attempt.
type Event struct {
	Seq  int       `json:"seq"`
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	// Text is the message, or a one-line summary for tool calls.
	Text string `json:"text,omitempty"`
	// Tool, CallID and Detail describe tool calls. A tool_result has the
	// CallID of the tool event it answers.
	Tool   string `json:"tool,omitempty"`
	CallID string `json:"call_id,omitempty"`
	Detail string `json:"detail,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

const (
	KindText       = "text"
	KindTool       = "tool"
	KindToolResult = "tool_result"
	KindNotice     = "notice"
	KindError      = "error"
	// KindSession carries the session id in Text. The engine stores it and
	// does not show it.
	KindSession = "session"
)

type Request struct {
	Dir         string
	Env         []string
	System      string // standing instructions for unattended work
	Prompt      string
	Model       string
	Effort      string
	Permissions string
	BudgetUSD   float64
	SessionID   string // continue this session
	Fork        bool   // continue a copy, leaving the original untouched
}

type Result struct {
	Output    string
	SessionID string
	CostUSD   float64
	Turns     int
	Denials   []string
}

type Harness interface {
	// Run blocks until the agent finishes. The result is filled in as far as
	// possible even when an error is returned.
	Run(ctx context.Context, req Request, emit func(Event)) (Result, error)
	// Resumes reports whether Request.SessionID is supported.
	Resumes() bool
}

// TakeOver is the command that continues a recorded session in a terminal,
// or nil for a harness that cannot. web/src/lib/harness.ts builds the same
// commands for the copy button.
func TakeOver(name, session string) []string {
	switch name {
	case "claude":
		return []string{"claude", "--resume", session}
	case "pi":
		return []string{"pi", "--session", session}
	}
	return nil
}

// lineWriter calls fn for each complete line written to it.
type lineWriter struct {
	buf bytes.Buffer
	fn  func(string)
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.buf.Write(p)
	for {
		i := bytes.IndexByte(l.buf.Bytes(), '\n')
		if i < 0 {
			return len(p), nil
		}
		line := string(l.buf.Next(i + 1))
		l.fn(strings.TrimRight(line, "\r\n"))
	}
}

func (l *lineWriter) flush() {
	if l.buf.Len() > 0 {
		l.fn(l.buf.String())
		l.buf.Reset()
	}
}

type processKey struct{}

// WithProcess reports the root process of an Exec while it is running. A zero
// PID means it has stopped. PIDs are transient and must not be persisted.
func WithProcess(ctx context.Context, report func(int)) context.Context {
	return context.WithValue(ctx, processKey{}, report)
}

// Exec runs a command in its own process group, passing on output by line.
// When ctx ends, or the command exits, the whole group is stopped.
func Exec(ctx context.Context, dir string, env, argv []string, stdin string, stdout, stderr func(string)) error {
	if _, err := exec.LookPath(argv[0]); err != nil {
		return err
	}
	// Keep a Mac from idling to sleep while a step works. Closing the lid still
	// sleeps, and the step carries on afterwards.
	if p, err := exec.LookPath("caffeinate"); err == nil {
		argv = append([]string{p, "-i"}, argv...)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(cleanEnv(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	out, errw := &lineWriter{fn: stdout}, &lineWriter{fn: stderr}
	cmd.Stdout, cmd.Stderr = out, errw
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second

	if err := cmd.Start(); err != nil {
		return err
	}
	if report, ok := ctx.Value(processKey{}).(func(int)); ok {
		report(cmd.Process.Pid)
		defer report(0)
	}
	err := cmd.Wait()
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // stragglers; an error means there were none
	out.flush()
	errw.flush()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil // the command succeeded but left a child holding its output open
	}
	return err
}

// cleanEnv drops the variables that mark a process as running inside Claude
// Code, so that steps start as ordinary sessions.
func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_SSE_PORT",
			"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_SESSION_ATTENDED",
			"CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS", "CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
			"CLAUDE_CODE_EXECPATH", "CLAUDE_EFFORT", "CLAUDE_PID", "AI_AGENT":
			continue
		}
		out = append(out, kv)
	}
	return out
}

// Command is any program that takes a prompt and writes its answer to stdout.
type Command struct {
	Argv []string
}

// PiCommand adapts a generic command to Pi's model flag. Configurations that already
// contain {{model}} keep control of where the argument goes.
type PiCommand struct {
	Argv []string
}

func (p PiCommand) Resumes() bool { return false }

func (p PiCommand) Run(ctx context.Context, req Request, emit func(Event)) (Result, error) {
	argv := p.Argv
	req.Model = strings.TrimSpace(req.Model)
	if req.Model != "" && !slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "{{model}}") }) {
		argv = append(slices.Clone(argv), "--model", req.Model)
	}
	return Command{Argv: argv}.Run(ctx, req, emit)
}

func (c Command) Resumes() bool { return false }

func (c Command) Run(ctx context.Context, req Request, emit func(Event)) (Result, error) {
	prompt := req.System + "\n\n" + req.Prompt
	stdin := prompt
	argv := make([]string, len(c.Argv))
	for i, a := range c.Argv {
		if strings.Contains(a, "{{prompt}}") {
			stdin = ""
		}
		a = strings.ReplaceAll(a, "{{model}}", req.Model)
		argv[i] = strings.ReplaceAll(a, "{{prompt}}", prompt)
	}
	var out []string
	var lastErr string
	err := Exec(ctx, req.Dir, req.Env, argv, stdin,
		func(l string) {
			out = append(out, l)
			emit(Event{Kind: KindText, Text: l})
		},
		func(l string) {
			if strings.TrimSpace(l) != "" {
				lastErr = l
				emit(Event{Kind: KindNotice, Text: l})
			}
		})
	res := Result{Output: strings.TrimSpace(strings.Join(out, "\n"))}
	if err != nil && lastErr != "" && ctx.Err() == nil {
		err = fmt.Errorf("%w: %s", err, lastErr)
	}
	return res, err
}
