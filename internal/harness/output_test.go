package harness

import (
	"context"
	"errors"
	"strings"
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
		var lines []string
		err := execOutput(context.Background(), t.TempDir(), nil, argv, "", func(line string) { lines = append(lines, line) }, func(string) {}, structured)
		if structured {
			if !errors.Is(err, errOversizedRecord) || len(lines) != 0 {
				t.Fatalf("oversized record: %v, %d lines", err, len(lines))
			}
		} else if err != nil || len(lines) != 1 || len(lines[0]) > maxTextLine || !strings.HasPrefix(lines[0], "[output truncated]") || !strings.HasSuffix(lines[0], "sentinel") {
			t.Fatalf("expected one truncated line: %v, %d lines", err, len(lines))
		}
	}
}
