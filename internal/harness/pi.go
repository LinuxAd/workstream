package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Pi runs the Pi coding agent in JSON mode.
type Pi struct {
	Bin string
	// Models maps the names workflows use, such as "opus", to Pi's
	// provider/model form.
	Models map[string]string
	// FreeModels, when set, are used in place of openrouter/free: the first,
	// then each of the others when one is rate limited.
	FreeModels []string

	extension string // a Pi extension to load for this run, set by Run

	// sleep is replaceable in tests; production waits between OpenRouter retries.
	sleep func(context.Context, time.Duration) error
}

func (p Pi) Resumes() bool { return true }

func (p Pi) args(req Request) []string {
	a := []string{"--mode", "json"}
	if req.Permissions == "read" {
		a = append(a, "--tools", "read,grep,find,ls", "--no-mcp")
	}
	if req.System != "" {
		a = append(a, "--append-system-prompt", req.System)
	}
	if m := p.model(req.Model); m != "" {
		a = append(a, "--model", m)
	}
	if p.extension != "" {
		a = append(a, "-e", p.extension)
	}
	if req.Effort != "" {
		a = append(a, "--thinking", req.Effort)
	}
	if req.SessionID != "" {
		if req.Fork {
			a = append(a, "--fork", req.SessionID)
		} else {
			a = append(a, "--session", req.SessionID)
		}
	}
	return a
}

// model returns Pi's name for a workflow's model, or "" when there is none.
// The Claude shorthands only mean something to Pi through a mapping: left to
// Pi they could resolve to a provider nobody chose. Any other name is a Pi
// model id someone typed, and Pi reports it if it is invalid.
func (p Pi) model(name string) string {
	name = strings.TrimSpace(name)
	if m := strings.TrimSpace(p.Models[name]); m != "" {
		return m
	}
	switch name {
	case "haiku", "sonnet", "opus":
		return ""
	}
	return name
}

// Free reports whether a workflow's model is one of OpenRouter's free ones.
func (p Pi) Free(name string) bool {
	m := p.model(name)
	return m == "openrouter/free" || strings.HasSuffix(m, ":free")
}

const maxOpenRouterRetries = 5

func (p Pi) Run(ctx context.Context, req Request, emit func(Event)) (Result, error) {
	if strings.TrimSpace(req.Model) != "" && p.model(req.Model) == "" {
		emit(Event{Kind: KindNotice, Text: fmt.Sprintf("Pi has no model mapped to %q, so it uses its own default", strings.TrimSpace(req.Model))})
	}
	model, tier, err := splitTier(p.model(req.Model))
	if err != nil {
		return Result{}, err
	}
	var free []string
	if model == "openrouter/free" && len(p.FreeModels) > 0 {
		free = p.FreeModels
		model, req.Model = free[0], free[0]
		p.Models = nil
	}
	if tier != "" {
		path, remove, err := costTierExtension(tier)
		if err != nil {
			return Result{}, err
		}
		defer remove()
		req.Model, p.extension = model, path
		p.Models = nil // already applied, and must not put the tier back
	}
	limit := maxOpenRouterRetries
	if req.FailFast {
		limit = 1
	}
	var total Result
	var models []string
	for retries, next := 0, 1; ; {
		res, err := p.runOnce(ctx, req, total.CostUSD, &models, emit)
		total.CostUSD += res.CostUSD
		total.Turns += res.Turns
		total.Usage.add(res.Usage)
		res.CostUSD, res.Turns, res.Usage = total.CostUSD, total.Turns, total.Usage
		if err == nil || errors.Is(err, ErrBudget) || retries == limit && next >= len(free) || !strings.HasPrefix(model, "openrouter/") || !retryableRateLimit(err) {
			return res, err
		}

		if res.SessionID != "" {
			req.SessionID, req.Fork = res.SessionID, false
		}
		if req.SessionID != "" {
			req.Prompt = "Continue the original task after OpenRouter's rate limit."
		}
		// OpenRouter's own "models" fallback did not act on a busy free model
		// when tried, so go through the list here before waiting.
		if next < len(free) {
			emit(Event{Kind: KindNotice, Text: fmt.Sprintf("%s returned 429; trying %s", req.Model, free[next])})
			req.Model = free[next]
			next++
			continue
		}
		if len(free) > 0 {
			req.Model, next = free[0], 1
		}
		retries++
		delay := time.Duration(retries) * time.Minute
		emit(Event{Kind: KindNotice, Text: fmt.Sprintf("OpenRouter returned 429; retrying in %s (%d of %d retries)", delay, retries, limit)})
		sleep := p.sleep
		if sleep == nil {
			sleep = sleepContext
		}
		if waitErr := sleep(ctx, delay); waitErr != nil {
			return res, waitErr
		}
	}
}

// retryableRateLimit reports a 429 that waiting a few minutes can clear. The
// daily limit on free models is not one.
func retryableRateLimit(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "429") && !strings.Contains(s, "per-day") && !strings.Contains(s, "per day")
}

// runOnce makes one try. spent is the cost of earlier tries, which counts
// towards the request's spending limit.
func (p Pi) runOnce(ctx context.Context, req Request, spent float64, models *[]string, emit func(Event)) (Result, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &piStream{dir: req.Dir, emit: emit, models: *models, budget: req.BudgetUSD, spent: spent, cancel: cancel}
	defer func() { *models = s.models }()
	err := execOutput(runCtx, req.Dir, req.Env, append([]string{p.Bin}, p.args(req)...), req.Prompt, syscall.SIGTERM, s.line, s.stderrLine, s.skippedLine)
	res, serr := s.result()
	switch {
	case ctx.Err() != nil:
		return res, err
	case s.over:
		return res, BudgetError(fmt.Sprintf("Stopped at its spending limit of $%.2f", req.BudgetUSD))
	case serr != nil && !errors.Is(serr, errPiNoResult):
		return res, serr
	case serr != nil && s.skipped:
		return res, errOversizedRecord
	case serr != nil && s.stderr.String() != "":
		return res, errors.New(strings.TrimSpace(s.stderr.String()))
	case err != nil:
		return res, fmt.Errorf("Pi stopped unexpectedly: %w", err)
	}
	return res, serr
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return nil
	}
}

var errPiNoResult = errors.New("Pi exited without giving a result")

// piTools maps Pi's tool names to the ones the UI knows how to show.
var piTools = map[string]string{
	"bash": "Bash", "read": "Read", "write": "Write", "edit": "Edit", "grep": "Grep",
	"find": "Glob", "web_search": "WebSearch", "fetch_content": "WebFetch",
}

type piLine struct {
	Type    string `json:"type"`
	ID      string `json:"id"` // session header
	Message struct {
		Role          string          `json:"role"`
		Model         string          `json:"model"`         // as requested
		ResponseModel string          `json:"responseModel"` // as reported by the provider, if it does
		Content       json.RawMessage `json:"content"`
		StopReason    string          `json:"stopReason"`
		ErrorMessage  string          `json:"errorMessage"`
		Usage         struct {
			Input      int `json:"input"`
			Output     int `json:"output"`
			CacheRead  int `json:"cacheRead"`
			CacheWrite int `json:"cacheWrite"`
			Cost       struct {
				Total float64 `json:"total"`
			} `json:"cost"`
		} `json:"usage"`
		ToolCallID string `json:"toolCallId"`
		IsError    bool   `json:"isError"`
	} `json:"message"`
}

type piBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// piStream turns Pi's JSON event stream into Events and a Result.
type piStream struct {
	dir  string
	emit func(Event)

	header    string   // session id from the header, held until Pi has answered
	sessionID string   // set once announced
	models    []string // reported so far, including by earlier tries
	cost      float64
	usage     Usage
	turns     int
	last      *piLine // the last assistant message
	lastText  string
	stderr    OutputTail
	skipped   bool // a line was too large to read

	budget, spent float64 // the limit, if any, and what earlier tries cost
	over          bool    // stopped at the limit before the final reply
	cancel        context.CancelFunc
}

func (s *piStream) stderrLine(line string) {
	if strings.TrimSpace(line) != "" {
		s.stderr.Limit = maxTextLine
		s.stderr.Add(line + "\n")
		s.emit(Event{Kind: KindNotice, Text: line})
	}
}

// skippedLine handles a line too large to read, given its start. Usually that
// is agent_end, which repeats every message of the run, or a tool result, and
// neither affects the result. An assistant message does: until another one
// follows there is no final reply, as an earlier one must not stand in for it.
func (s *piStream) skippedLine(head string) {
	if !s.skipped {
		s.skipped = true
		s.emit(Event{Kind: KindNotice, Text: oversizedNotice})
	}
	kind, role := recordKind(head)
	if kind == "" || kind == "message_end" && (role == "" || role == "assistant") {
		s.last, s.lastText = nil, ""
	}
}

func (s *piStream) line(line string) {
	var l piLine
	if json.Unmarshal([]byte(line), &l) != nil {
		if strings.TrimSpace(line) != "" {
			s.emit(Event{Kind: KindNotice, Text: line})
		}
		return
	}
	switch l.Type {
	case "session":
		s.header = l.ID
	case "message_end": // message_update is per token, and is not recorded
		switch l.Message.Role {
		case "assistant":
			s.assistant(l)
		case "toolResult":
			s.emit(Event{Kind: KindToolResult, CallID: l.Message.ToolCallID, Detail: clip(resultText(l.Message.Content), 6000), Failed: l.Message.IsError})
		}
	}
}

func (s *piStream) assistant(l piLine) {
	// Pi may not have saved the session before it answers, and the engine
	// falls back to a full handover when there is no id.
	if s.sessionID == "" && s.header != "" {
		s.sessionID = s.header
		s.emit(Event{Kind: KindSession, Text: s.sessionID})
	}
	model := l.Message.ResponseModel
	if model == "" && l.Message.StopReason != "error" {
		model = l.Message.Model
	}
	if model != "" && !slices.Contains(s.models, model) {
		s.models = append(s.models, model)
		s.emit(Event{Kind: KindModel, Text: model})
	}
	u := l.Message.Usage
	before := s.spent + s.cost
	s.cost += u.Cost.Total
	// The reply that crosses the limit is kept if it was the last one anyway.
	if s.budget > 0 && before < s.budget && s.spent+s.cost >= s.budget && l.Message.StopReason != "stop" {
		s.over = true
		s.cancel()
	}
	s.usage.add(Usage{InputTokens: u.Input, OutputTokens: u.Output, CacheReadTokens: u.CacheRead, CacheCreationTokens: u.CacheWrite})
	s.turns++
	s.last = &l
	s.lastText = ""

	var bs []piBlock
	json.Unmarshal(l.Message.Content, &bs)
	var texts []string
	for _, b := range bs {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				texts = append(texts, b.Text)
				s.emit(Event{Kind: KindText, Text: b.Text})
			}
		case "toolCall":
			tool := b.Name
			if n, ok := piTools[tool]; ok {
				tool = n
			}
			s.emit(Event{Kind: KindTool, Tool: tool, CallID: b.ID, Text: summarise(tool, b.Arguments, s.dir), Detail: detail(tool, b.Arguments)})
		}
	}
	s.lastText = strings.TrimSpace(strings.Join(texts, "\n"))
}

// result reports what the stream amounted to. Pi exits 0 on a model error, so
// only the last assistant message says whether the step failed: an error can be
// followed by an automatic retry.
func (s *piStream) result() (Result, error) {
	res := Result{SessionID: s.sessionID, CostUSD: s.cost, Turns: s.turns, Usage: s.usage, Output: s.lastText}
	if s.last == nil {
		return res, errPiNoResult
	}
	switch s.last.Message.StopReason {
	case "error":
		if m := s.last.Message.ErrorMessage; m != "" {
			return res, errors.New(m)
		}
		return res, errors.New("Pi reported an error")
	case "aborted":
		return res, errors.New("Pi stopped before it finished")
	case "length":
		return res, errors.New("The model reached its output limit")
	}
	return res, nil
}
