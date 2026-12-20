package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type processKey struct {
	run, step string
	attempt   int
}

// Process is a snapshot, not a record of everything the attempt has run.
type Process struct {
	PID     int    `json:"pid"`
	PPID    int    `json:"ppid"`
	Elapsed string `json:"elapsed"`
	Command string `json:"command"`
	Depth   int    `json:"depth"`
}

// Processes returns the current descendants of a running attempt. Never use a
// persisted PID: after a restart it might refer to an unrelated process.
func (e *Engine) Processes(run, step string, attempt int) ([]Process, error) {
	key := processKey{run, step, attempt}
	e.mu.Lock()
	r := e.runs[run]
	if r == nil || r.Steps[step] == nil || attempt < 0 || attempt >= len(r.Steps[step].Attempts) {
		e.mu.Unlock()
		return nil, ErrNotFound
	}
	pid := e.processes[key]
	e.mu.Unlock()
	if pid == 0 {
		return []Process{}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-ww", "-axo", "pid=,ppid=,etime=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("could not inspect processes: %w", err)
	}
	processes := processTree(string(out), pid, os.Getpid())
	e.mu.Lock()
	current := e.processes[key] == pid
	e.mu.Unlock()
	if !current {
		return []Process{}, nil
	}
	return processes, nil
}

// processTree only returns the root and its descendants, and requires the root
// to still be our child. The snapshot can change while ps is running.
func processTree(output string, root, parent int) []Process {
	byParent := map[int][]Process{}
	byPID := map[int]Process{}
	var found bool
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		p := Process{PID: pid, PPID: ppid, Elapsed: fields[2], Command: strings.Join(fields[3:], " ")}
		if chars := []rune(p.Command); len(chars) > 4000 {
			p.Command = string(chars[:4000]) + "…"
		}
		byParent[ppid] = append(byParent[ppid], p)
		byPID[pid] = p
		if pid == root && ppid == parent {
			found = true
		}
	}
	out := []Process{}
	if !found {
		return out
	}
	seen := map[int]bool{}
	var add func(int, int)
	add = func(pid, depth int) {
		if seen[pid] || len(out) >= 200 {
			return
		}
		seen[pid] = true
		p, ok := byPID[pid]
		if !ok {
			return
		}
		p.Depth = depth
		out = append(out, p)
		for _, child := range byParent[pid] {
			add(child.PID, depth+1)
		}
	}
	add(root, 0)
	return out
}
