package harness

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestParseClaudeRateLimitUnifiedWindows(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	raw := json.RawMessage(`{
		"status": "allowed",
		"resetsAt": 1798000000,
		"rateLimitType": "five_hour",
		"overageStatus": "allowed",
		"overageResetsAt": 1799000000,
		"isUsingOverage": false,
		"unifiedWindows": {
			"five_hour": { "utilization": 0.24, "resetsAt": 1798000000 },
			"seven_day": { "utilization": 0.13, "resetsAt": 1798500000 },
			"seven_day_opus": { "utilization": 0.42, "resetsAt": 1798500000 }
		}
	}`)
	u, ok := parseClaudeRateLimit(raw, now)
	if !ok {
		t.Fatal("expected ok")
	}
	if u.Status != "allowed" || u.FiveHour == nil || u.FiveHour.Utilization != 0.24 {
		t.Fatalf("unexpected five_hour: %+v", u)
	}
	if u.SevenDay == nil || u.SevenDay.Utilization != 0.13 {
		t.Fatalf("unexpected seven_day: %+v", u)
	}
	if w, ok := u.Windows["seven_day_opus"]; !ok || w.Utilization != 0.42 {
		t.Fatalf("unexpected extra windows: %+v", u.Windows)
	}
	if !u.UpdatedAt.Equal(now) {
		t.Fatalf("got UpdatedAt %v, want %v", u.UpdatedAt, now)
	}
}

func TestParseClaudeRateLimitFallback(t *testing.T) {
	raw := json.RawMessage(`{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.91,"resetsAt":1798000000}`)
	u, ok := parseClaudeRateLimit(raw, time.Now())
	if !ok {
		t.Fatal("expected ok")
	}
	if u.FiveHour == nil || u.FiveHour.Utilization != 0.91 || u.FiveHour.ResetsAt != 1798000000 {
		t.Fatalf("expected fallback five_hour window, got %+v", u)
	}
}

func TestClaudeRateLimitCallbackAndStore(t *testing.T) {
	var got *ClaudeUsage
	bin := script(t, `cat > /dev/null
echo '{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.35,"resetsAt":1798000000},"seven_day":{"utilization":0.20,"resetsAt":1798500000}}}}'
echo '{"type":"result","subtype":"success","result":"ok","total_cost_usd":0.01,"num_turns":1}'
`)
	_, err := Claude{
		Bin: bin,
		OnRateLimit: func(u ClaudeUsage) {
			cp := u
			got = &cp
		},
	}.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "hi"}, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.FiveHour == nil || got.FiveHour.Utilization != 0.35 {
		t.Fatalf("unexpected callback snapshot: %+v", got)
	}

	home := t.TempDir()
	store := OpenClaudeUsage(home)
	if store.Get() != nil {
		t.Fatal("expected empty store")
	}
	store.Record(*got)

	reloaded := OpenClaudeUsage(home).Get()
	if reloaded == nil || reloaded.SevenDay == nil || reloaded.SevenDay.Utilization != 0.20 {
		t.Fatalf("unexpected reloaded snapshot: %+v", reloaded)
	}
}
