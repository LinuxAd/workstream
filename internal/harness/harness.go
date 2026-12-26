// Package harness runs agent command-line programs and normalises what they report.
package harness

import (
	"bytes"
	"context"
	"encoding/json"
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
	// KindModel carries, in Text, a model that answered. It can differ from
	// the one requested. The engine stores it with the attempt.
	KindModel = "model"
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
	// Integrations loads the user's own MCP servers and skills. Claude Code only.
	Integrations bool
	SessionID    string // continue this session
	Fork         bool   // continue a copy, leaving the original untouched
	// FailFast gives up on a rate limit sooner, as another model can take over.
	FailFast bool
	// Earlier is the last total reported for SessionID, already recorded.
	Earlier Spend
}

type Result struct {
	Output    string
	SessionID string
	CostUSD   float64
	Turns     int
	Denials   []string
	Usage
	// Session is the session's running total, from a harness that reports one.
	Session *Spend
}

// Spend is a cost and the tokens behind it.
type Spend struct {
	CostUSD float64 `json:"cost_usd,omitempty"`
	Usage
}

// since is what was spent after earlier. A total below the earlier one started
// again from zero.
func (s Spend) since(earlier Spend) Spend {
	if s.CostUSD < earlier.CostUSD {
		return s
	}
	return Spend{s.CostUSD - earlier.CostUSD, Usage{
		InputTokens:         max(0, s.InputTokens-earlier.InputTokens),
		OutputTokens:        max(0, s.OutputTokens-earlier.OutputTokens),
		CacheReadTokens:     max(0, s.CacheReadTokens-earlier.CacheReadTokens),
		CacheCreationTokens: max(0, s.CacheCreationTokens-earlier.CacheCreationTokens),
	}}
}

// Usage counts the tokens behind a cost. Input excludes the cached tokens,
// which are counted, and priced, separately.
type Usage struct {
	InputTokens         int `json:"input_tokens,omitempty"`
	OutputTokens        int `json:"output_tokens,omitempty"`
	CacheReadTokens     int `json:"cache_read_tokens,omitempty"`
	CacheCreationTokens int `json:"cache_creation_tokens,omitempty"`
}

func (u *Usage) add(v Usage) {
	u.InputTokens += v.InputTokens
	u.OutputTokens += v.OutputTokens
	u.CacheReadTokens += v.CacheReadTokens
	u.CacheCreationTokens += v.CacheCreationTokens
}

// ErrBudget matches, with errors.Is, a run stopped by a spending limit.
var ErrBudget = errors.New("spending limit reached")

// BudgetError is an ErrBudget with its own wording.
type BudgetError string

func (e BudgetError) Error() string        { return string(e) }
func (e BudgetError) Is(target error) bool { return target == ErrBudget }

type Harness interface {
	// Run blocks until the agent finishes. The result is filled in as far as
	// possible even when an error is returned.
	Run(ctx context.Context, req Request, emit func(Event)) (Result, error)
	// Resumes reports whether Request.SessionID is supported.
	Resumes() bool
}

// TakeOver is the command that continues a recorded session in a terminal,
// or nil for a harness that cannot. web/src/lib/harness.ts builds the same
// commands from backend plugin metadata for the copy button.
func TakeOver(name, session string) []string {
	return Builtins().TakeOver(name, session)
}

const maxRecord = 1024 * 1024
const maxTextLine = 16 * 1024

// maxHead is how much of the start of a skipped record is kept to identify it.
const maxHead = 512

const oversizedNotice = "Skipped a line of agent output that was too large to read"

// errOversizedRecord means the final result is missing and was perhaps on a
// skipped line.
var errOversizedRecord = fmt.Errorf("structured harness output exceeded %d bytes on one line", maxRecord)

// lineWriter bounds incomplete lines, even when a subprocess never emits a
// newline. With skipped set, a line over the limit is not delivered in
// truncated form: skipped gets its first bytes instead.
type lineWriter struct {
	line    OutputTail
	head    []byte
	fn      func(string)
	skipped func(head string)
}

func (l *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		part, rest, found := bytes.Cut(p, []byte{'\n'})
		if l.skipped != nil {
			l.head = append(l.head, part[:min(len(part), maxHead-len(l.head))]...)
		}
		l.line.Add(string(part))
		if found {
			l.finishLine()
		}
		p = rest
	}
	return n, nil
}

func (l *lineWriter) finishLine() {
	if l.skipped != nil && l.line.Truncated {
		l.skipped(string(l.head))
	} else {
		l.fn(strings.TrimRight(l.line.String(), "\r"))
	}
	l.line.data = l.line.data[:0]
	l.line.Truncated = false
	l.head = l.head[:0]
}

func (l *lineWriter) flush() {
	if len(l.line.data) != 0 {
		l.finishLine()
	}
}

// recordKind reads the type of a JSON record, and the role of its message, from
// the start of the record. Both CLIs write these keys first. Either is empty
// when it is not where it is expected.
func recordKind(head string) (kind, role string) {
	d := json.NewDecoder(strings.NewReader(head))
	next := func(want json.Token) bool {
		t, err := d.Token()
		return err == nil && t == want
	}
	str := func() string {
		t, _ := d.Token()
		s, _ := t.(string)
		return s
	}
	if !next(json.Delim('{')) || !next("type") {
		return "", ""
	}
	kind = str()
	if next("message") && next(json.Delim('{')) && next("role") {
		role = str()
	}
	return kind, role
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
	return execOutput(ctx, dir, env, argv, stdin, syscall.SIGTERM, stdout, stderr, nil)
}

// execOutput is Exec, but with skipped set stdout holds structured records:
// they may be up to maxRecord long, and skipped gets the start of any longer one.
// The group is sent stop first, then SIGTERM if it is still running.
func execOutput(ctx context.Context, dir string, env, argv []string, stdin string, stop syscall.Signal, stdout, stderr, skipped func(string)) error {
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
	out, errw := &lineWriter{fn: stdout, line: OutputTail{Limit: maxTextLine}}, &lineWriter{fn: stderr, line: OutputTail{Limit: maxTextLine}}
	if skipped != nil {
		out.skipped, out.line.Limit = skipped, maxRecord
	}
	cmd.Stdout, cmd.Stderr = out, errw
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	exited := make(chan struct{})
	cmd.Cancel = func() error {
		if stop != syscall.SIGTERM {
			go func() {
				select {
				case <-exited:
				case <-time.After(3 * time.Second):
					syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				}
			}()
		}
		return syscall.Kill(-cmd.Process.Pid, stop)
	}
	cmd.WaitDelay = 5 * time.Second

	if err := cmd.Start(); err != nil {
		return err
	}
	if report, ok := ctx.Value(processKey{}).(func(int)); ok {
		report(cmd.Process.Pid)
		defer report(0)
	}
	err := cmd.Wait()
	close(exited)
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
// Code, so that steps start as ordinary sessions. It also drops WORKSPACE_REPO,
// which would name another run's repo if Workstream was itself started by a step.
func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_SSE_PORT",
			"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_SESSION_ATTENDED",
			"CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS", "CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
			"CLAUDE_CODE_EXECPATH", "CLAUDE_EFFORT", "CLAUDE_PID", "AI_AGENT",
			"WORKSPACE_REPO":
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
		a = strings.ReplaceAll(a, "{{effort}}", req.Effort)
		argv[i] = strings.ReplaceAll(a, "{{prompt}}", prompt)
	}
	out := OutputTail{Limit: 256 * 1024}
	var lastErr string
	err := Exec(ctx, req.Dir, req.Env, argv, stdin,
		func(l string) {
			out.Add(l)
			out.Add("\n")
			emit(Event{Kind: KindText, Text: l})
		},
		func(l string) {
			if strings.TrimSpace(l) != "" {
				lastErr = l
				emit(Event{Kind: KindNotice, Text: l})
			}
		})
	res := Result{Output: strings.TrimSpace(out.String())}
	if err != nil && lastErr != "" && ctx.Err() == nil {
		err = fmt.Errorf("%w: %s", err, lastErr)
	}
	return res, err
}
