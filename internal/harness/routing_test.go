package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSplitTier(t *testing.T) {
	const use = ` is not a cost tier. Use openrouter/auto-code with @low, @medium or @high`
	cases := []struct{ in, name, tier, err string }{
		{"openrouter/auto-code@low", "openrouter/auto-code", "low", ""},
		{"openrouter/auto-code@medium", "openrouter/auto-code", "medium", ""},
		{"openrouter/auto@high", "openrouter/auto", "high", ""},
		{"openrouter/auto-code", "openrouter/auto-code", "", ""},
		{"other/model@v1", "other/model@v1", "", ""},
		{"", "", "", ""},
		{"openrouter/auto-code@cheap", "", "", `"cheap"` + use},
		{"openrouter/auto-code@", "", "", `""` + use},
		{"openrouter/free@low", "", "", "openrouter/free has no cost tiers. Only openrouter/auto-code and openrouter/auto do"},
	}
	for _, c := range cases {
		name, tier, err := splitTier(c.in)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if name != c.name || tier != c.tier || got != c.err {
			t.Errorf("splitTier(%q) = %q, %q, %q", c.in, name, tier, got)
		}
	}
}

// tierPi records its arguments and the extension it was given. Its first call
// is rate limited.
const tierPi = `cat >/dev/null
printf '%s\n' "$@" >> args.txt
while [ $# -gt 0 ]; do [ "$1" = -e ] && { cat "$2" >> ext.js; echo "$2" >> path.txt; }; shift; done
if [ -f again ]; then
  echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ok"}],"stopReason":"stop"}}'
else
  touch again
  echo '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"429"}}'
fi`

func TestPiCostTier(t *testing.T) {
	dir := t.TempDir()
	p := Pi{Bin: script(t, tierPi), Models: map[string]string{"haiku": "openrouter/auto-code@low"},
		sleep: func(context.Context, time.Duration) error { return nil }}
	if _, err := p.Run(context.Background(), Request{Dir: dir, Model: "haiku"}, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if args := read("args.txt"); strings.Count(args, "--model\nopenrouter/auto-code\n") != 2 || strings.Contains(args, "@") {
		t.Errorf("args = %s", args)
	}
	if ext := read("ext.js"); strings.Count(ext, `{"cost_tier":"low","id":"auto-router"}`) != 2 {
		t.Errorf("both tries need the tier: %s", ext)
	}
	for _, path := range strings.Fields(read("path.txt")) {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s was left behind: %v", path, err)
		}
	}
}

func TestPiBadCostTier(t *testing.T) {
	dir := t.TempDir()
	p := Pi{Bin: script(t, tierPi), sleep: func(context.Context, time.Duration) error { return nil }}
	_, err := p.Run(context.Background(), Request{Dir: dir, Model: "openrouter/auto-code@cheap"}, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), `"cheap" is not a cost tier`) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "args.txt")); !os.IsNotExist(err) {
		t.Error("Pi was started with a bad tier")
	}
}

func TestPiWithoutTierLoadsNoExtension(t *testing.T) {
	dir := t.TempDir()
	p := Pi{Bin: script(t, tierPi), sleep: func(context.Context, time.Duration) error { return nil }}
	if _, err := p.Run(context.Background(), Request{Dir: dir, Model: "openrouter/auto-code"}, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "args.txt")); strings.Contains(string(b), "-e\n") {
		t.Errorf("args = %s", b)
	}
}

func TestPiCostTierOnMappedRouter(t *testing.T) {
	dir := t.TempDir()
	p := Pi{Bin: script(t, tierPi), Models: map[string]string{"openrouter/auto-code": "openrouter/auto-code@high"},
		sleep: func(context.Context, time.Duration) error { return nil }}
	if _, err := p.Run(context.Background(), Request{Dir: dir, Model: "openrouter/auto-code"}, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "args.txt")); strings.Contains(string(b), "@") {
		t.Errorf("the tier reached Pi: %s", b)
	}
}

func TestPiFreeModels(t *testing.T) {
	list := []string{"openrouter/a/one:free", "openrouter/b/two:free"}
	for _, model := range []string{"openrouter/free", "haiku"} {
		dir := t.TempDir()
		p := Pi{Bin: script(t, tierPi), Models: map[string]string{"haiku": "openrouter/free"}, FreeModels: list,
			sleep: func(context.Context, time.Duration) error { return nil }}
		if _, err := p.Run(context.Background(), Request{Dir: dir, Model: model}, func(Event) {}); err != nil {
			t.Fatal(err)
		}
		args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
		if strings.Count(string(args), "--model\nopenrouter/a/one:free\n") != 2 {
			t.Errorf("%s: args = %s", model, args)
		}
		ext, _ := os.ReadFile(filepath.Join(dir, "ext.js"))
		if strings.Count(string(ext), `models: ["a/one:free","b/two:free"],`) != 2 || strings.Contains(string(ext), "plugins") {
			t.Errorf("%s: extension = %s", model, ext)
		}
	}
}

func TestPiFreeModelsLeaveOtherModelsAlone(t *testing.T) {
	dir := t.TempDir()
	p := Pi{Bin: script(t, tierPi), FreeModels: []string{"openrouter/a/one:free"},
		sleep: func(context.Context, time.Duration) error { return nil }}
	if _, err := p.Run(context.Background(), Request{Dir: dir, Model: "openrouter/auto"}, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "args.txt")); strings.Contains(string(b), "-e\n") || !strings.Contains(string(b), "openrouter/auto") {
		t.Errorf("args = %s", b)
	}
}

func TestPiFree(t *testing.T) {
	p := Pi{Models: map[string]string{"haiku": "openrouter/free", "opus": "openrouter/auto@high"}}
	for model, want := range map[string]bool{"haiku": true, "openrouter/a/b:free": true, "opus": false, "sonnet": false, "": false} {
		if p.Free(model) != want {
			t.Errorf("Free(%q) = %v", model, !want)
		}
	}
}
