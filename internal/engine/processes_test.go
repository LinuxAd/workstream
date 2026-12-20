package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/LinuxAd/multi-tasker/internal/harness"
)

func TestProcessTree(t *testing.T) {
	input := ` 100 1 01:00 unrelated secret
 101 42 00:20 pi -p
 102 101 00:18 bash -c sleep 20
 103 102 00:17 sleep 20
 104 1 00:10 unrelated child
`
	got := processTree(input, 101, 42)
	if len(got) != 3 || got[0].PID != 101 || got[1].PID != 102 || got[2].PID != 103 || got[2].Depth != 2 || got[1].Command != "bash -c sleep 20" {
		t.Fatalf("processes = %+v", got)
	}
	if got := processTree(input, 101, 43); len(got) != 0 {
		t.Fatalf("accepted a root that is not our child: %+v", got)
	}
	long := processTree("1 42 00:01 "+strings.Repeat("x", 5000), 1, 42)
	if len([]rune(long[0].Command)) != 4001 {
		t.Fatalf("command not capped: %d", len([]rune(long[0].Command)))
	}
}

func TestProcessesForRunningAttempt(t *testing.T) {
	f := start(t, "steps: [{id: sh, type: shell, run: 'sleep 30 & wait'}]", func(context.Context, int, harness.Request) (string, error) { return "", nil })
	deadline := time.Now().Add(5 * time.Second)
	var got []Process
	var err error
	for time.Now().Before(deadline) {
		got, err = f.e.Processes("r", "sh", 0)
		if err == nil && len(got) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || len(got) < 2 {
		t.Fatalf("running process tree = %+v, %v", got, err)
	}
	if got[0].Depth != 0 || got[1].Depth != 1 || !strings.Contains(got[len(got)-1].Command, "sleep") {
		t.Fatalf("wrong process tree: %+v", got)
	}
	if _, err := f.e.Processes("r", "sh", -1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("negative attempt: %v", err)
	}
	if _, err := f.e.Processes("r", "missing", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown step: %v", err)
	}
	f.must(f.e.Cancel("r"))
	f.wait(Cancelled)
	got, err = f.e.Processes("r", "sh", 0)
	if err != nil || len(got) != 0 {
		t.Fatalf("finished process tree = %+v, %v", got, err)
	}
}
