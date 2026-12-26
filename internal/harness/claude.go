package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Claude runs Claude Code in print mode.
type Claude struct {
	Bin         string
	Hooks       bool // run the user's Claude Code hooks inside steps
	OnRateLimit func(ClaudeUsage)
}

func (c Claude) Resumes() bool { return true }

func (c Claude) args(req Request) []string {
	a := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-prompts", "none"}
	switch req.Permissions {
	case "read":
		a = append(a, "--permission-mode", "dontAsk",
			"--allowed-tools", "Read,Grep,Glob,WebSearch,WebFetch,Bash(git log:*),Bash(git diff:*),Bash(git show:*),Bash(git status:*),Bash(ls:*)",
			"--disallowed-tools", "Edit,Write,NotebookEdit")
	case "edit":
		a = append(a, "--permission-mode", "acceptEdits")
	case "full":
		a = append(a, "--permission-mode", "bypassPermissions")
	default:
		a = append(a, "--permission-mode", "auto")
	}
	if !c.Hooks {
		a = append(a, "--settings", `{"disableAllHooks":true}`)
	}
	// MCP servers and skills roughly double a step's starting context.
	if !req.Integrations {
		a = append(a, "--strict-mcp-config", "--disable-slash-commands")
	}
	if req.System != "" {
		a = append(a, "--append-system-prompt", req.System)
	}
	if req.Model != "" {
		a = append(a, "--model", req.Model)
	}
	if req.Effort != "" {
		a = append(a, "--effort", req.Effort)
	}
	if req.BudgetUSD > 0 {
		a = append(a, "--max-budget-usd", fmt.Sprint(req.BudgetUSD))
	}
	if req.SessionID != "" {
		a = append(a, "--resume", req.SessionID)
		if req.Fork {
			a = append(a, "--fork-session")
		}
	}
	return a
}

type claudeLine struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Parent    string `json:"parent_tool_use_id"`
	Error     string `json:"error"`
	Message   struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`

	// result
	IsError  bool     `json:"is_error"`
	Result   string   `json:"result"`
	Errors   []string `json:"errors"`
	Cost     float64  `json:"total_cost_usd"`
	NumTurns int      `json:"num_turns"`
	Denials  []struct {
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"tool_input"`
	} `json:"permission_denials"`
	// By model. Unlike the line's "usage", this covers the same work as the
	// cost, including subagents.
	ModelUsage map[string]struct {
		Input         int `json:"inputTokens"`
		Output        int `json:"outputTokens"`
		CacheRead     int `json:"cacheReadInputTokens"`
		CacheCreation int `json:"cacheCreationInputTokens"`
	} `json:"modelUsage"`

	// rate_limit_event
	RateLimitInfo json.RawMessage `json:"rate_limit_info"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (c Claude) Run(ctx context.Context, req Request, emit func(Event)) (Result, error) {
	var res Result
	var final *claudeLine
	var models []string
	var limit string
	var skipped bool
	stderr := OutputTail{Limit: maxTextLine}

	// Interrupted, Claude Code still reports its cost. SIGTERM would lose it.
	err := execOutput(ctx, req.Dir, req.Env, append([]string{c.Bin}, c.args(req)...), req.Prompt, syscall.SIGINT,
		func(line string) {
			var l claudeLine
			if json.Unmarshal([]byte(line), &l) != nil {
				if strings.TrimSpace(line) != "" {
					emit(Event{Kind: KindNotice, Text: line})
				}
				return
			}
			if l.SessionID != "" && l.SessionID != res.SessionID {
				res.SessionID = l.SessionID
				emit(Event{Kind: KindSession, Text: l.SessionID})
			}
			switch l.Type {
			case "assistant", "user":
				if l.Parent == "" {
					if l.Type == "assistant" {
						limit = "" // Claude may recover and send another reply.
						if l.Error == "rate_limit" {
							limit = "Claude Code reached a rate limit"
						}
						if m := l.Message.Model; m != "" && m != "<synthetic>" && !slices.Contains(models, m) {
							models = append(models, m)
							emit(Event{Kind: KindModel, Text: m})
						}
					}
					for _, e := range blocks(l, req.Dir) {
						if l.Type == "assistant" && e.Kind == KindText &&
							(l.Error == "rate_limit" || l.Message.Model == "<synthetic>" && usageLimit(e.Text)) {
							limit = strings.TrimSpace(e.Text)
						}
						emit(e)
					}
				}
			case "rate_limit_event":
				if c.OnRateLimit != nil {
					if u, ok := parseClaudeRateLimit(l.RateLimitInfo, time.Now()); ok {
						c.OnRateLimit(u)
					}
				}
			case "result":
				final = &l
			}
		},
		func(line string) {
			if strings.TrimSpace(line) != "" {
				stderr.Add(line + "\n")
			}
		},
		func(head string) {
			if !skipped {
				skipped = true
				emit(Event{Kind: KindNotice, Text: oversizedNotice})
			}
			// An earlier result must not stand in for one that was skipped.
			if kind, _ := recordKind(head); kind == "" || kind == "result" {
				final = nil
			}
		})

	if final != nil {
		res.Output = strings.TrimSpace(final.Result)
		total := Spend{CostUSD: final.Cost}
		res.Turns = final.NumTurns
		for _, u := range final.ModelUsage {
			total.add(Usage{u.Input, u.Output, u.CacheRead, u.CacheCreation})
		}
		// A resumed or forked session's totals include what it spent before.
		spent := total.since(req.Earlier)
		res.CostUSD, res.Usage, res.Session = spent.CostUSD, spent.Usage, &total
		for _, d := range final.Denials {
			res.Denials = append(res.Denials, strings.TrimSpace(d.Tool+" "+summarise(d.Tool, d.Input, req.Dir)))
		}
	}
	switch {
	case ctx.Err() != nil:
		return res, err
	case usageLimit(res.Output):
		// Claude can exit 0 with is_error:false and a limit notice as its result.
		// Keep the notice as the error, not as output that would hide prior activity on Continue.
		message := res.Output
		res.Output = ""
		return res, errors.New(message)
	case final != nil && final.Subtype == "error_max_budget_usd":
		return res, BudgetError(failure(final))
	case final != nil && final.IsError:
		return res, errors.New(failure(final))
	case limit != "":
		return res, errors.New(limit)
	case final == nil && skipped:
		return res, errOversizedRecord
	case final == nil && stderr.String() != "":
		return res, errors.New(strings.TrimSpace(stderr.String()))
	case err != nil:
		return res, fmt.Errorf("Claude Code stopped unexpectedly: %w", err)
	case final == nil:
		return res, errors.New("Claude Code exited without giving a result")
	}
	return res, nil
}

// usageLimit matches Claude Code's subscription limit notices, not arbitrary
// mentions of rate limits in an agent's answer.
func usageLimit(text string) bool {
	text = strings.TrimSpace(text)
	if strings.Contains(text, "\n") {
		return false
	}
	for _, prefix := range []string{"You've hit your limit", "You've hit your session limit", "You've hit your weekly limit"} {
		if rest, ok := strings.CutPrefix(text, prefix); ok {
			return rest == "" || strings.HasPrefix(rest, " · resets ") || strings.HasPrefix(rest, " for Claude messages.")
		}
	}
	return false
}

func failure(l *claudeLine) string {
	switch {
	case l.Subtype == "error_max_budget_usd":
		return "The step reached its budget limit"
	case l.Result != "":
		return l.Result
	case len(l.Errors) > 0:
		return strings.Join(l.Errors, "\n")
	}
	return "Claude Code reported an error: " + l.Subtype
}

func blocks(l claudeLine, dir string) []Event {
	var bs []claudeBlock
	if json.Unmarshal(l.Message.Content, &bs) != nil {
		return nil // plain string content is an echo of our own prompt
	}
	var out []Event
	for _, b := range bs {
		switch b.Type {
		case "text":
			if l.Type == "assistant" && strings.TrimSpace(b.Text) != "" {
				out = append(out, Event{Kind: KindText, Text: b.Text})
			}
		case "tool_use":
			out = append(out, Event{Kind: KindTool, Tool: b.Name, CallID: b.ID, Text: summarise(b.Name, b.Input, dir), Detail: detail(b.Name, b.Input)})
		case "tool_result":
			out = append(out, Event{Kind: KindToolResult, CallID: b.ToolUseID, Detail: clip(resultText(b.Content), 6000), Failed: b.IsError})
		}
	}
	return out
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	var out []string
	for _, p := range parts {
		if p.Text != "" {
			out = append(out, p.Text)
		} else if p.Type != "" {
			out = append(out, "["+p.Type+"]")
		}
	}
	return strings.Join(out, "\n")
}

// summarise picks the one input that best identifies a tool call.
func summarise(tool string, input json.RawMessage, dir string) string {
	var m map[string]any
	json.Unmarshal(input, &m)
	for _, k := range []string{"file_path", "notebook_path", "command", "pattern", "query", "url", "description", "skill", "prompt", "path"} {
		s, ok := m[k].(string)
		if !ok || s == "" {
			continue
		}
		if k == "file_path" || k == "notebook_path" || k == "path" {
			if rel, err := filepath.Rel(dir, s); err == nil && filepath.IsLocal(rel) {
				s = rel
			}
		}
		s, _, _ = strings.Cut(s, "\n")
		return clip(s, 200)
	}
	return ""
}

func detail(tool string, input json.RawMessage) string {
	var m map[string]any
	json.Unmarshal(input, &m)
	str := func(k string) string { s, _ := m[k].(string); return s }
	switch tool {
	case "Bash":
		return clip(str("command"), 6000)
	case "Write":
		return clip(str("content"), 6000)
	case "Edit":
		if edits, ok := m["edits"].([]any); ok { // Pi
			var diffs []string
			for _, e := range edits {
				if em, ok := e.(map[string]any); ok {
					oldText, _ := em["oldText"].(string)
					newText, _ := em["newText"].(string)
					diffs = append(diffs, diff(oldText, newText))
				}
			}
			return clip(strings.Join(diffs, "\n"), 6000)
		}
		return clip(diff(str("old_string"), str("new_string")), 6000)
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return clip(string(b), 6000)
}

// diff shows an edit as removed and added lines.
func diff(oldText, newText string) string {
	return prefixLines("- ", oldText) + "\n" + prefixLines("+ ", newText)
}

func prefixLines(p, s string) string {
	return p + strings.ReplaceAll(s, "\n", "\n"+p)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
