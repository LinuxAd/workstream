package harness

import (
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestCommandBoundsSustainedOutput(t *testing.T) {
	c := Command{Argv: []string{"sh", "-c", `yes 'an ordinary log line' | head -n 30000; echo sentinel`}}
	result, err := c.Run(context.Background(), Request{Dir: t.TempDir()}, func(Event) {})
	if err != nil || len(result.Output) > 256*1024 || !strings.HasPrefix(result.Output, "[output truncated]") || !strings.HasSuffix(result.Output, "sentinel") {
		t.Fatalf("expected a bounded tail ending in sentinel, got %d bytes, %v", len(result.Output), err)
	}
}

func TestBoundLineWithoutNewline(t *testing.T) {
	argv := []string{"sh", "-c", "head -c 2200000 /dev/zero | tr '\\000' x; printf sentinel"}
	for _, structured := range []bool{false, true} {
		var lines, heads []string
		var skipped func(string)
		if structured {
			skipped = func(head string) { heads = append(heads, head) }
		}
		err := execOutput(context.Background(), t.TempDir(), nil, argv, "", syscall.SIGTERM, func(line string) { lines = append(lines, line) }, func(string) {}, skipped)
		if structured {
			if err != nil || len(lines) != 0 || len(heads) != 1 || heads[0] != strings.Repeat("x", maxHead) {
				t.Fatalf("oversized record: %v, %d lines, %d skipped", err, len(lines), len(heads))
			}
		} else if err != nil || len(lines) != 1 || len(lines[0]) > maxTextLine || !strings.HasPrefix(lines[0], "[output truncated]") || !strings.HasSuffix(lines[0], "sentinel") {
			t.Fatalf("expected one truncated line: %v, %d lines", err, len(lines))
		}
	}
}

// bigLine is a shell function that prints one record over maxRecord: its first
// argument, padding, then its second.
const bigLine = `cat >/dev/null
big() { printf '%s' "$1"; head -c 1100000 /dev/zero | tr '\000' x; printf '%s\n' "$2"; }
`

type oversizedCase struct {
	name, body string
	// want is the output, or with fails, part of the error.
	want  string
	fails bool
}

func testOversized(t *testing.T, cases []oversizedCase, harness func(bin string) Harness) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var notices int
			res, err := harness(script(t, bigLine+c.body)).Run(context.Background(), Request{Dir: t.TempDir(), BudgetUSD: 1}, func(e Event) {
				if len(e.Text)+len(e.Detail) > maxTextLine {
					t.Errorf("a %s event carries part of the skipped line", e.Kind)
				}
				if e.Kind == KindNotice && strings.Contains(e.Text, "too large") {
					notices++
				}
			})
			if c.fails {
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("err = %v, want %q", err, c.want)
				}
			} else if err != nil || res.Output != c.want {
				t.Errorf("output = %q, err = %v, want %q", res.Output, err, c.want)
			}
			if notices != 1 {
				t.Errorf("%d notices of a skipped line, want 1", notices)
			}
		})
	}
}

func TestClaudeOversizedLines(t *testing.T) {
	const (
		tool   = `big '{"type":"user","session_id":"s1","message":{"content":"' '"}}'` + "\n"
		done   = `echo '{"type":"result","subtype":"success","result":"Done"}'` + "\n"
		result = `big '{"type":"result","subtype":"success","result":"' '"}'` + "\n"
	)
	tooLarge := errOversizedRecord.Error()
	testOversized(t, []oversizedCase{
		{"tool result", tool + tool + done, "Done", false},
		{"after the result", done + tool, "Done", false},
		{"result", result, tooLarge, true},
		{"result after an earlier one", done + result, tooLarge, true},
		{"unreadable after the result", done + `big '' ''`, tooLarge, true},
		{"no result", tool + `echo noise >&2; exit 1`, tooLarge, true},
		{"failed exit", tool + done + `exit 3`, "stopped unexpectedly", true},
		{"error result", tool + `echo '{"type":"result","is_error":true,"result":"Bad key"}'`, "Bad key", true},
		{"budget", tool + `echo '{"type":"result","subtype":"error_max_budget_usd","is_error":true}'`, "budget limit", true},
		{"usage limit", tool + `echo '{"type":"assistant","error":"rate_limit","message":{"content":[]}}'`, "rate limit", true},
	}, func(bin string) Harness { return Claude{Bin: bin} })
}

func TestPiOversizedLines(t *testing.T) {
	message := func(reason, text, extra string) string {
		return `echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}],"stopReason":"` + reason + `"` + extra + `}}'` + "\n"
	}
	const (
		tool  = `big '{"type":"message_end","message":{"role":"toolResult","toolCallId":"c1","content":"' '"}}'` + "\n"
		end   = `big '{"type":"agent_end","messages":[{"role":"assistant","content":"' '"}]}'` + "\n"
		reply = `big '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"' '"}],"stopReason":"stop"}}'` + "\n"
	)
	working, done := message("toolUse", "Working", ""), message("stop", "Done", "")
	tooLarge := errOversizedRecord.Error()
	testOversized(t, []oversizedCase{
		{"agent_end", working + done + end, "Done", false},
		{"tool result", working + tool + done, "Done", false},
		{"earlier reply", reply + tool + done + end, "Done", false},
		{"final reply", working + reply + end, tooLarge, true},
		{"final reply without a newline", working + `big '{"type":"message_end","message":{"role":"assistant","content":"' '' | tr -d '\n'`, tooLarge, true},
		{"role not first", done + `big '{"type":"message_end","message":{"content":"' '","role":"toolResult"}}'`, tooLarge, true},
		{"unreadable", done + `big '' ''`, tooLarge, true},
		{"no reply", end + `echo noise >&2; exit 1`, tooLarge, true},
		{"failed exit", done + end + `exit 3`, "stopped unexpectedly", true},
		{"error reply", message("error", "", `,"errorMessage":"Bad key"`) + end, "Bad key", true},
		{"budget", tool + message("toolUse", "", `,"usage":{"cost":{"total":2}}`) + `sleep 5`, "spending limit", true},
	}, func(bin string) Harness { return Pi{Bin: bin} })
}

func TestOversizedLineCancelled(t *testing.T) {
	for name, harness := range map[string]func(string) Harness{
		"claude": func(bin string) Harness { return Claude{Bin: bin} },
		"pi":     func(bin string) Harness { return Pi{Bin: bin} },
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			stopped := errors.New("stopped by the user")
			_, err := harness(script(t, bigLine+`big '{"type":"user","message":"' '"}'; sleep 30`)).Run(ctx, Request{Dir: t.TempDir()}, func(e Event) {
				if e.Kind == KindNotice {
					cancel(stopped)
				}
			})
			if !errors.Is(err, stopped) {
				t.Errorf("err = %v, want the cancellation", err)
			}
		})
	}
}

func TestLineWriterSkipsOversizedRecords(t *testing.T) {
	var lines, heads []string
	w := &lineWriter{
		line:    OutputTail{Limit: maxRecord},
		fn:      func(l string) { lines = append(lines, l) },
		skipped: func(h string) { heads = append(heads, h) },
	}
	exact := strings.Repeat("e", maxRecord)
	w.Write([]byte("before\n" + exact + "\nstart"))
	for range 100 {
		w.Write([]byte(strings.Repeat("x", 100_000)))
		if len(w.head) > maxHead || cap(w.line.data) > 2*maxRecord {
			t.Fatalf("kept %d and %d bytes of one line", len(w.head), cap(w.line.data))
		}
	}
	w.Write([]byte("\nafter\n"))
	if !slices.Equal(lines, []string{"before", exact, "after"}) {
		t.Errorf("%d lines delivered, want the three that fit", len(lines))
	}
	if len(heads) != 1 || len(heads[0]) != maxHead || !strings.HasPrefix(heads[0], "startxxx") {
		t.Errorf("skipped = %.20q", heads)
	}
}
