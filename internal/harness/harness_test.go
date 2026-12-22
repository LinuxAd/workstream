package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(p, []byte("#!/bin/bash\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeStream(t *testing.T) {
	dir := t.TempDir()
	bin := script(t, `cat > prompt.txt; printf '%s\n' "$@" > args.txt
echo '{"type":"system","subtype":"init","session_id":"s1"}'
echo '{"type":"assistant","session_id":"s1","message":{"model":"claude-opus-4-6","content":[{"type":"thinking","thinking":""},{"type":"text","text":"Hello"}]}}'
echo '{"type":"assistant","session_id":"s1","message":{"model":"claude-opus-4-6","content":[{"type":"tool_use","id":"t1","name":"Write","input":{"file_path":"'$PWD'/a/b.txt","content":"hi"}}]}}'
echo '{"type":"user","session_id":"s1","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"ok"}],"is_error":false}]}}'
echo '{"type":"assistant","session_id":"s1","message":{"model":"<synthetic>","content":[]}}'
echo '{"type":"assistant","parent_tool_use_id":"t9","session_id":"s1","message":{"model":"claude-haiku-4-5","content":[{"type":"text","text":"subagent noise"}]}}'
echo '{"type":"result","subtype":"success","session_id":"s1","is_error":false,"result":"Done","total_cost_usd":0.5,"num_turns":3,"usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4},"modelUsage":{"a":{"inputTokens":10,"outputTokens":20,"cacheReadInputTokens":30,"cacheCreationInputTokens":40},"b":{"inputTokens":1,"outputTokens":2,"cacheReadInputTokens":3,"cacheCreationInputTokens":4}},"permission_denials":[{"tool_name":"Bash","tool_input":{"command":"rm -rf /"}}]}'`)
	// macOS temp directories are symlinks, and $PWD is resolved.
	dir, _ = filepath.EvalSymlinks(dir)
	var events []Event
	res, err := Claude{Bin: bin}.Run(context.Background(), Request{Dir: dir, Prompt: "do it", System: "sys", Model: "opus", Permissions: "read", SessionID: "old", Fork: true}, func(e Event) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "Done" || res.SessionID != "s1" || res.CostUSD != 0.5 || res.Turns != 3 || len(res.Denials) != 1 || res.Denials[0] != "Bash rm -rf /" {
		t.Errorf("result = %+v", res)
	}
	if want := (Usage{InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheCreationTokens: 44}); res.Usage != want {
		t.Errorf("usage = %+v, want every model's added up: %+v", res.Usage, want)
	}
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, " "); got != "session model text tool tool_result" {
		t.Errorf("events = %s", got)
	}
	if events[1].Text != "claude-opus-4-6" {
		t.Errorf("model event = %+v", events[1])
	}
	if events[3].Text != "a/b.txt" || events[3].Detail != "hi" {
		t.Errorf("tool event = %+v", events[3])
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
	for _, want := range []string{"--resume\nold\n--fork-session", "--model\nopus", "dontAsk", "disableAllHooks"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("args lack %q", want)
		}
	}
	if p, _ := os.ReadFile(filepath.Join(dir, "prompt.txt")); string(p) != "do it" {
		t.Errorf("prompt = %q", p)
	}
}

func TestClaudeWithoutModelUsage(t *testing.T) {
	bin := script(t, `echo '{"type":"result","subtype":"success","result":"Done","total_cost_usd":0.5,"usage":{"input_tokens":1}}'`)
	res, err := Claude{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir()}, func(Event) {})
	if err != nil || res.Output != "Done" || res.CostUSD != 0.5 || res.Usage != (Usage{}) {
		t.Errorf("result = %+v, %v", res, err)
	}
}

func TestClaudeFailures(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"api error": {`echo '{"type":"result","subtype":"success","is_error":true,"result":"Bad model"}'; exit 1`, "Bad model"},
		"budget":    {`echo '{"type":"result","subtype":"error_max_budget_usd","is_error":true}'; exit 1`, "budget limit"},
		"stderr":    {`echo 'No conversation found' >&2; exit 1`, "No conversation found"},
		"silent":    {`exit 0`, "without giving a result"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Claude{Bin: script(t, c.body)}.Run(context.Background(), Request{Dir: t.TempDir()}, func(Event) {})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestClaudeBudgetIsErrBudget(t *testing.T) {
	bin := script(t, `echo '{"type":"result","subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":1.5}'; exit 1`)
	res, err := Claude{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir()}, func(Event) {})
	if !errors.Is(err, ErrBudget) || res.CostUSD != 1.5 {
		t.Errorf("result = %+v, %v", res, err)
	}
}

func TestClaudeUsageLimit(t *testing.T) {
	const notice = "You've hit your session limit · resets 5pm (UTC)"
	record := func(line string) string { return "cat <<'EOF'\n" + line + "\nEOF\n" }
	result := func(text string) string {
		return record(`{"type":"result","subtype":"success","is_error":false,"result":` + strconv.Quote(text) + `}`)
	}
	assistantLimit := record(`{"type":"assistant","error":"rate_limit","message":{"content":[{"type":"text","text":"API Error: 429 Rate limit exceeded"}]}}`)
	syntheticLimit := record(`{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":` + strconv.Quote(notice) + `}]}}`)
	recovered := record(`{"type":"assistant","message":{"content":[{"type":"text","text":"Done"}]}}`)
	cases := map[string]struct{ body, output, failure string }{
		"successful result with a limit notice": {result(notice), "", notice},
		"synthetic limit notice":                {syntheticLimit + result(""), "", notice},
		"terminal API limit":                    {assistantLimit + result(""), "", "429 Rate limit exceeded"},
		"recovered API limit":                   {assistantLimit + recovered + result("Done"), "Done", ""},
		"ordinary answer about limits":          {result("You've hit your limit in this example."), "You've hit your limit in this example.", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			res, err := Claude{Bin: script(t, c.body)}.Run(context.Background(), Request{Dir: t.TempDir()}, func(Event) {})
			if c.failure == "" && err != nil || c.failure != "" && (err == nil || !strings.Contains(err.Error(), c.failure)) {
				t.Errorf("err = %v, want %q", err, c.failure)
			}
			if res.Output != c.output {
				t.Errorf("output = %q, want %q", res.Output, c.output)
			}
		})
	}
}

func TestCommandHarness(t *testing.T) {
	run := func(argv ...string) (Result, error) {
		return Command{Argv: argv}.Run(context.Background(), Request{Dir: t.TempDir(), System: "S", Prompt: "P", Model: "m"}, func(Event) {})
	}
	if res, err := run("cat"); err != nil || res.Output != "S\n\nP" {
		t.Errorf("stdin: %+v %v", res, err)
	}
	if res, err := run("echo", "{{model}}:{{prompt}}"); err != nil || res.Output != "m:S\n\nP" {
		t.Errorf("argument: %+v %v", res, err)
	}
	if _, err := run("bash", "-c", "echo nope >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("failure: %v", err)
	}
}

func TestPiCommandModel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		model string
		args  []string
		want  string
	}{
		{name: "selected model", model: "provider/model", args: []string{"-p"}, want: "-p\n--model\nprovider/model\n"},
		{name: "blank model", args: []string{"-p"}, want: "-p\n"},
		{name: "configured placeholder", model: "provider/model", args: []string{"--model", "{{model}}", "-p"}, want: "--model\nprovider/model\n-p\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := script(t, `printf '%s\n' "$@" > args.txt`)
			_, err := PiCommand{Argv: append([]string{bin}, tc.args...)}.Run(context.Background(), Request{Dir: dir, Prompt: "P", Model: tc.model}, func(Event) {})
			if err != nil {
				t.Fatal(err)
			}
			args, err := os.ReadFile(filepath.Join(dir, "args.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if string(args) != tc.want {
				t.Errorf("args = %q, want %q", args, tc.want)
			}
		})
	}
}

func TestCancelStopsChildren(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := Exec(ctx, dir, nil, []string{"bash", "-c", "(sleep 2; touch survived) & wait"}, "", func(string) {}, func(string) {})
	if err == nil || time.Since(start) > 1500*time.Millisecond {
		t.Errorf("err = %v after %s", err, time.Since(start))
	}
	time.Sleep(2200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "survived")); err == nil {
		t.Error("child process outlived the cancelled step")
	}
}

func TestTakeOver(t *testing.T) {
	for _, c := range []struct {
		name string
		want []string
	}{
		{"claude", []string{"claude", "--resume", "s1"}},
		{"pi", []string{"pi", "--session", "s1"}},
		{"codex", nil},
		{"", nil},
	} {
		if got := TakeOver(c.name, "s1"); !slices.Equal(got, c.want) {
			t.Errorf("TakeOver(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestClaudeArgsIntegrations(t *testing.T) {
	for _, flag := range []string{"--strict-mcp-config", "--disable-slash-commands"} {
		if !slices.Contains((Claude{}).args(Request{}), flag) {
			t.Errorf("args lack %s by default", flag)
		}
		if slices.Contains((Claude{}).args(Request{Integrations: true}), flag) {
			t.Errorf("args have %s with integrations", flag)
		}
	}
}
