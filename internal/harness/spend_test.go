package harness

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestClaudeCountsOnlyNewSpendingInAResumedSession(t *testing.T) {
	bin := script(t, `cat >/dev/null; echo '{"type":"result","subtype":"success","total_cost_usd":1.5,"modelUsage":{"m":{"inputTokens":10,"outputTokens":20,"cacheReadInputTokens":30,"cacheCreationInputTokens":40}},"result":"ok"}'`)
	for name, c := range map[string]struct {
		earlier Spend
		cost    float64
		usage   Usage
	}{
		"total carried over": {Spend{1, Usage{4, 5, 6, 7}}, 0.5, Usage{6, 15, 24, 33}},
		"total from zero":    {Spend{2, Usage{40, 50, 60, 70}}, 1.5, Usage{10, 20, 30, 40}},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Claude{Bin: bin}.Run(context.Background(), Request{Dir: t.TempDir(), SessionID: "s", Earlier: c.earlier}, func(Event) {})
			if err != nil || res.CostUSD != c.cost || res.Usage != c.usage {
				t.Errorf("result = %+v, %v", res, err)
			}
			if res.Session == nil || *res.Session != (Spend{1.5, Usage{10, 20, 30, 40}}) {
				t.Errorf("session = %+v", res.Session)
			}
		})
	}
}

func TestClaudeStoppedEarlyKeepsItsCost(t *testing.T) {
	bin := script(t, `cat >/dev/null
trap 'echo "{\"type\":\"result\",\"subtype\":\"error_during_execution\",\"is_error\":true,\"total_cost_usd\":0.25}"; exit 0' INT
trap 'exit 143' TERM
echo '{"type":"system","session_id":"s"}'
while :; do sleep 0.05; done`)
	cause := errors.New("out of time")
	ctx, cancel := context.WithCancelCause(context.Background())
	res, err := Claude{Bin: bin}.Run(ctx, Request{Dir: t.TempDir()}, func(e Event) {
		if e.Kind == KindSession {
			cancel(cause)
		}
	})
	if !errors.Is(err, cause) || res.CostUSD != 0.25 {
		t.Errorf("result = %+v, %v", res, err)
	}
}

func TestClaudeIgnoringAnInterruptIsStillStopped(t *testing.T) {
	bin := script(t, `cat >/dev/null
trap '' INT
echo '{"type":"system","session_id":"s"}'
while :; do sleep 0.05; done`)
	ctx, cancel := context.WithCancel(context.Background())
	began := time.Now()
	_, err := Claude{Bin: bin}.Run(ctx, Request{Dir: t.TempDir()}, func(e Event) {
		if e.Kind == KindSession {
			cancel()
		}
	})
	if err == nil || time.Since(began) > 4500*time.Millisecond {
		t.Errorf("stopped after %v: %v", time.Since(began), err)
	}
}
