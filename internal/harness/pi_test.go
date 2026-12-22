package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPiArgs(t *testing.T) {
	p := Pi{Models: map[string]string{"opus": "openrouter/x", "haiku": "  "}}
	cases := []struct {
		name string
		req  Request
		has  []string
		lack []string
	}{
		{"read", Request{Permissions: "read"}, []string{"--tools read,grep,find,ls --no-mcp"}, nil},
		{"auto", Request{Permissions: "auto"}, nil, []string{"--tools", "--no-mcp"}},
		{"effort", Request{Effort: "high"}, []string{"--thinking high"}, nil},
		{"mapped model", Request{Model: "opus"}, []string{"--model openrouter/x"}, nil},
		{"qualified model", Request{Model: "a/b"}, []string{"--model a/b"}, nil},
		{"unmapped claude name", Request{Model: "sonnet"}, nil, []string{"--model"}},
		{"blank mapping", Request{Model: "haiku"}, nil, []string{"--model"}},
		{"unmapped bare name", Request{Model: " gpt-5 "}, []string{"--model gpt-5"}, nil},
		{"resume", Request{SessionID: "s1"}, []string{"--session s1"}, []string{"--fork"}},
		{"fork", Request{SessionID: "s1", Fork: true}, []string{"--fork s1"}, []string{"--session"}},
		{"system", Request{System: "sys"}, []string{"--append-system-prompt sys"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args := strings.Join(p.args(c.req), " ")
			if !strings.HasPrefix(args, "--mode json") {
				t.Errorf("args = %q, want them to start with --mode json", args)
			}
			for _, w := range c.has {
				if !strings.Contains(args, w) {
					t.Errorf("args = %q, lack %q", args, w)
				}
			}
			for _, w := range c.lack {
				if strings.Contains(args, w) {
					t.Errorf("args = %q, should lack %q", args, w)
				}
			}
		})
	}
}

func TestPiStream(t *testing.T) {
	dir := t.TempDir()
	bin := script(t, `cat > prompt.txt
echo '{"type":"session","version":3,"id":"s1","cwd":"x"}'
echo '{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"do it"}]}}'
echo '{"type":"message_update","message":{"role":"assistant","content":[{"type":"text","text":"Hel"}]}}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"secret"},{"type":"text","text":"Hello"},{"type":"toolCall","id":"c1","name":"write","arguments":{"path":"'$PWD'/a/b.txt","content":"hi"}}],"usage":{"input":1,"output":2,"cacheRead":3,"cacheWrite":4,"cost":{"total":0.2}},"stopReason":"toolUse"}}'
echo '{"type":"tool_execution_end","toolCallId":"c1","toolName":"write","result":{"content":[{"type":"text","text":"ok"}]},"isError":false}'
echo '{"type":"message_end","message":{"role":"toolResult","toolCallId":"c1","toolName":"write","content":[{"type":"text","text":"Wrote it"}],"isError":false}}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"more secret"},{"type":"text","text":"Done"}],"usage":{"input":10,"output":20,"cacheRead":30,"cacheWrite":40,"cost":{"total":0.3}},"stopReason":"stop"}}'`)
	// macOS temp directories are symlinks, and $PWD is resolved.
	dir, _ = filepath.EvalSymlinks(dir)
	var events []Event
	res, err := Pi{Bin: bin}.Run(context.Background(), Request{Dir: dir, Prompt: "do it"}, func(e Event) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "Done" || res.SessionID != "s1" || res.CostUSD != 0.5 || res.Turns != 2 {
		t.Errorf("result = %+v", res)
	}
	if want := (Usage{InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheCreationTokens: 44}); res.Usage != want {
		t.Errorf("usage = %+v, want every message's added up: %+v", res.Usage, want)
	}
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Kind)
		if strings.Contains(e.Text+e.Detail, "secret") {
			t.Errorf("event shows thinking: %+v", e)
		}
	}
	if got := strings.Join(kinds, " "); got != "session text tool tool_result text" {
		t.Errorf("events = %s", got)
	}
	if events[2].Tool != "Write" || events[2].Text != "a/b.txt" || events[2].Detail != "hi" {
		t.Errorf("tool = %+v", events[2])
	}
	if events[3].CallID != "c1" || events[3].CallID != events[2].CallID || events[3].Detail != "Wrote it" || events[3].Failed {
		t.Errorf("tool result = %+v", events[3])
	}
	if p, _ := os.ReadFile(filepath.Join(dir, "prompt.txt")); string(p) != "do it" {
		t.Errorf("prompt = %q", p)
	}
}

func TestPiToolNames(t *testing.T) {
	bin := script(t, `cat >/dev/null
echo '{"type":"session","id":"s1"}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"toolCall","id":"1","name":"bash","arguments":{"command":"ls"}},{"type":"toolCall","id":"2","name":"read","arguments":{"path":"a"}},{"type":"toolCall","id":"3","name":"edit","arguments":{"path":"a","edits":[{"oldText":"one\ntwo","newText":"three"},{"oldText":"x","newText":"y"}]}},{"type":"toolCall","id":"4","name":"grep","arguments":{"pattern":"p"}},{"type":"toolCall","id":"5","name":"find","arguments":{"pattern":"*.go"}},{"type":"toolCall","id":"6","name":"web_search","arguments":{"query":"q"}},{"type":"toolCall","id":"7","name":"fetch_content","arguments":{"url":"http://u"}},{"type":"toolCall","id":"8","name":"ls","arguments":{"path":"."}}],"stopReason":"stop"}}'`)
	var tools []string
	var edit Event
	_, err := Pi{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir()}, func(e Event) {
		if e.Kind == KindTool {
			tools = append(tools, e.Tool)
			if e.Tool == "Edit" {
				edit = e
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(tools, " "); got != "Bash Read Edit Grep Glob WebSearch WebFetch ls" {
		t.Errorf("tools = %s", got)
	}
	if want := "- one\n- two\n+ three\n- x\n+ y"; edit.Detail != want {
		t.Errorf("edit detail = %q, want %q", edit.Detail, want)
	}
}

func TestPiFailures(t *testing.T) {
	msg := func(reason, extra string) string {
		return `cat >/dev/null; echo '{"type":"session","id":"s1"}'; echo '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"` + reason + `"` + extra + `}}'`
	}
	cases := map[string]struct{ body, want string }{
		"error":   {msg("error", `,"errorMessage":"Bad key"`), "Bad key"},
		"aborted": {msg("aborted", ""), "stopped before it finished"},
		"length":  {msg("length", ""), "output limit"},
		"stderr":  {`echo 'No session found' >&2; exit 1`, "No session found"},
		"silent":  {`exit 0`, "without giving a result"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Pi{Bin: script(t, c.body)}.Run(context.Background(), Request{Dir: t.TempDir()}, func(Event) {})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestPiRecoversFromRetry(t *testing.T) {
	bin := script(t, `cat >/dev/null
echo '{"type":"session","id":"s1"}'
echo '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"overloaded"}}'
echo '{"type":"auto_retry_start","attempt":1}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ok"}],"stopReason":"stop"}}'`)
	res, err := Pi{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir()}, func(Event) {})
	if err != nil || res.Output != "ok" {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestPiRetriesOpenRouterRateLimits(t *testing.T) {
	dir := t.TempDir()
	bin := script(t, `n=$(cat count 2>/dev/null || echo 0)
n=$((n+1)); echo "$n" > count
printf '%s\n' "$@" >> args.txt
printf '\n---prompt---\n' >> prompts.txt
cat >> prompts.txt
printf '\n' >> prompts.txt
echo '{"type":"session","id":"s'"$n"'"}'
if [ "$n" -lt 3 ]; then
  echo '{"type":"message_end","message":{"role":"assistant","model":"openrouter/free","responseModel":"m/one","content":[],"stopReason":"error","errorMessage":"API Error: 429 rate limit exceeded","usage":{"input":1,"output":2,"cacheRead":3,"cacheWrite":4,"cost":{"total":0.25}}}}'
else
  echo '{"type":"message_end","message":{"role":"assistant","model":"openrouter/free","responseModel":"m/two","content":[{"type":"text","text":"done"}],"stopReason":"stop","usage":{"input":1,"output":2,"cacheRead":3,"cacheWrite":4,"cost":{"total":0.25}}}}'
fi`)
	var delays []time.Duration
	var notices, models []string
	p := Pi{Bin: bin, sleep: func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}}
	res, err := p.Run(context.Background(), Request{Dir: dir, Model: "openrouter/free", Prompt: "original"}, func(e Event) {
		if e.Kind == KindNotice {
			notices = append(notices, e.Text)
		}
		if e.Kind == KindModel {
			models = append(models, e.Text)
		}
	})
	if got := strings.Join(models, " "); got != "m/one m/two" {
		t.Errorf("models = %q, want each once across retries", got)
	}
	if err != nil || res.Output != "done" || res.SessionID != "s3" || res.CostUSD != 0.75 || res.Turns != 3 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if want := (Usage{InputTokens: 3, OutputTokens: 6, CacheReadTokens: 9, CacheCreationTokens: 12}); res.Usage != want {
		t.Errorf("usage = %+v, want %+v across retries", res.Usage, want)
	}
	if len(delays) != 2 || delays[0] != time.Minute || delays[1] != 2*time.Minute || len(notices) != 2 {
		t.Errorf("delays = %v, notices = %q", delays, notices)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
	for _, want := range []string{"--model\nopenrouter/free", "--session\ns1", "--session\ns2"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("args lack %q:\n%s", want, args)
		}
	}
	prompts, _ := os.ReadFile(filepath.Join(dir, "prompts.txt"))
	if strings.Count(string(prompts), "Continue the original task") != 2 || strings.Count(string(prompts), "original\n") != 1 {
		t.Errorf("prompts = %q", prompts)
	}
}

func TestPiSessionNeedsAnswer(t *testing.T) {
	bin := script(t, `cat >/dev/null; echo '{"type":"session","id":"s1"}'`)
	var events []Event
	res, _ := Pi{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir()}, func(e Event) { events = append(events, e) })
	if res.SessionID != "" {
		t.Errorf("session id = %q, want none", res.SessionID)
	}
	for _, e := range events {
		if e.Kind == KindSession {
			t.Errorf("unexpected session event %+v", e)
		}
	}
}

func TestPiUnmappedModel(t *testing.T) {
	bin := script(t, `cat >/dev/null; echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ok"}],"stopReason":"stop"}}'; echo 'warning from pi' >&2`)
	var mu sync.Mutex // stdout and stderr arrive on separate goroutines, as the engine's emit expects
	var events []Event
	_, err := Pi{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir(), Model: "sonnet"}, func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	var notices []string
	for _, e := range events {
		if e.Kind == KindNotice {
			notices = append(notices, e.Text)
		}
	}
	if len(notices) != 2 || !strings.Contains(notices[0], "sonnet") || notices[1] != "warning from pi" {
		t.Errorf("notices = %q", notices)
	}
}

func TestPiPassedThroughModelHasNoNotice(t *testing.T) {
	bin := script(t, `cat >/dev/null; echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ok"}],"stopReason":"stop"}}'`)
	_, err := Pi{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir(), Model: "gpt-5"}, func(e Event) {
		if e.Kind == KindNotice {
			t.Errorf("unexpected notice %q", e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPiReportsModels(t *testing.T) {
	bin := script(t, `cat >/dev/null
say() { echo '{"type":"message_end","message":{"role":"assistant",'"$1"'"content":[{"type":"text","text":"ok"}],"stopReason":"'"$2"'"}}'; }
say '"model":"openrouter/auto-code","responseModel":"a/one",' toolUse
say '"model":"openrouter/auto-code","responseModel":"b/two",' toolUse
say '"model":"openrouter/auto-code","responseModel":"a/one",' toolUse
say '"model":"never-answered",' error
say '' toolUse
say '"model":"gemini-pro",' stop`)
	var models []string
	_, err := Pi{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir()}, func(e Event) {
		if e.Kind == KindModel {
			models = append(models, e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(models, " "); got != "a/one b/two gemini-pro" {
		t.Errorf("models = %q", got)
	}
}

func TestPiRateLimitsThatAreNotWorthWaitingFor(t *testing.T) {
	for name, tc := range map[string]struct {
		message  string
		failFast bool
		calls    int
	}{
		"fail fast":   {"429 rate limit exceeded", true, 2},
		"daily limit": {"429 Rate limit exceeded: free-models-per-day", false, 1},
		"per day":     {"429 limit of 50 requests per day", false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			bin := script(t, `cat >/dev/null; echo '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"`+tc.message+`"}}'; echo x >> calls`)
			dir := t.TempDir()
			p := Pi{Bin: bin, sleep: func(context.Context, time.Duration) error { return nil }}
			_, err := p.Run(context.Background(), Request{Dir: dir, Model: "openrouter/free", FailFast: tc.failFast}, func(Event) {})
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if err == nil || strings.Count(string(calls), "x") != tc.calls {
				t.Errorf("err = %v, calls = %q, want %d", err, calls, tc.calls)
			}
		})
	}
}

func TestPiStopsAtItsSpendingLimit(t *testing.T) {
	reply := func(reason, text string) string {
		return `echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}],"stopReason":"` + reason + `","usage":{"cost":{"total":0.6}}}}'` + "\n"
	}
	head := `echo '{"type":"session","id":"s1"}'` + "\n"
	bin := script(t, head+reply("toolUse", "one")+reply("toolUse", "two")+"exec sleep 30")
	res, err := Pi{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir(), BudgetUSD: 1}, func(Event) {})
	if !errors.Is(err, ErrBudget) || err.Error() != "Stopped at its spending limit of $1.00" {
		t.Fatalf("err = %v", err)
	}
	if res.CostUSD != 1.2 || res.Output != "two" || res.SessionID != "s1" {
		t.Errorf("res = %+v", res)
	}
	// A final reply that crosses the limit is kept.
	bin = script(t, head+reply("toolUse", "one")+reply("stop", "done"))
	res, err = Pi{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir(), BudgetUSD: 1}, func(Event) {})
	if err != nil || res.Output != "done" {
		t.Errorf("res = %+v, %v", res, err)
	}
}

func TestPiDoesNotRetryOverItsLimit(t *testing.T) {
	bin := script(t, `echo '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"429 rate limit exceeded","usage":{"cost":{"total":0.6}}}}'`)
	slept := 0
	p := Pi{Bin: bin, sleep: func(context.Context, time.Duration) error { slept++; return nil }}
	res, err := p.Run(context.Background(), Request{Dir: t.TempDir(), Model: "openrouter/free", BudgetUSD: 1}, func(Event) {})
	if !errors.Is(err, ErrBudget) || slept != 1 || res.CostUSD != 1.2 {
		t.Errorf("res = %+v, err = %v, slept %d times", res, err, slept)
	}
}

func TestPiMovesThroughFreeModelsBeforeWaiting(t *testing.T) {
	dir := t.TempDir()
	bin := script(t, `n=$(cat count 2>/dev/null || echo 0)
n=$((n+1)); echo "$n" > count
while [ $# -gt 0 ]; do [ "$1" = --model ] && echo "$2" >> models.txt; shift; done
echo '{"type":"session","id":"s1"}'
if [ "$n" -lt 4 ]; then
  echo '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"429 busy"}}'
else
  echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop"}}'
fi`)
	waits := 0
	p := Pi{Bin: bin, Models: map[string]string{"haiku": "openrouter/free"}, FreeModels: []string{"openrouter/a:free", "openrouter/b:free"},
		sleep: func(context.Context, time.Duration) error { waits++; return nil }}
	res, err := p.Run(context.Background(), Request{Dir: dir, Model: "haiku", FailFast: true}, func(Event) {})
	if err != nil || res.Output != "done" || waits != 1 {
		t.Fatalf("res = %+v, err = %v, waits = %d", res, err, waits)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "models.txt"))
	if want := "openrouter/a:free\nopenrouter/b:free\nopenrouter/a:free\nopenrouter/b:free\n"; string(got) != want {
		t.Errorf("models = %q, want %q", got, want)
	}
}
