package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/workflow"
)

// WatchRun mirrors output without giving Herdr ownership of a harness process.
func (s *Server) WatchRun(run engine.Summary, dir, workspace string) {
	if s.Config.Get().Terminal != config.TerminalHerdr || len(agentSteps(run.Steps)) == 0 {
		return
	}
	if err := watchInHerdr(run, dir, workspace); err != nil {
		log.Printf("could not show run %s in Herdr: %v", run.ID, err)
	}
}

const herdrRunPrefix = "Workstream · "

func herdrRunName(title, id string) string {
	return herdrRunPrefix + title + " (" + id + ")"
}

type herdrCLI func(args ...string) ([]byte, error)

func watchInHerdr(run engine.Summary, dir, workspace string) error {
	bin, err := findHerdr()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	// Bound both individual commands and the overall background operation.
	setup, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	call := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(setup, 2*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, bin, args...).Output()
	}
	if _, err := call("ls"); err != nil {
		if runtime.GOOS != "darwin" {
			return err
		}
		ctx, cancel := context.WithTimeout(setup, 10*time.Second)
		defer cancel()
		if err := exec.CommandContext(ctx, opener(), "-g", "-a", "Herdr").Run(); err != nil {
			return err
		}
		for {
			if _, err := call("ls"); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("Herdr did not open in time")
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	return layoutRun(call, run, self, dir, workspace)
}

type herdrResult struct {
	Space string `json:"space"`
	Tab   string `json:"tab"`
	Pane  string `json:"pane"`
	Error string `json:"error"`
}

func (call herdrCLI) do(command string, args map[string]any) (herdrResult, error) {
	var result herdrResult
	b, err := json.Marshal(args)
	if err != nil {
		return result, err
	}
	out, err := call("do", command, string(b))
	if err == nil {
		err = json.Unmarshal(out, &result)
		if err == nil && result.Error != "" {
			err = fmt.Errorf("%s", result.Error)
		}
	}
	if err != nil {
		return result, fmt.Errorf("%s: %w", command, err)
	}
	return result, nil
}

func agentSteps(steps []engine.StepSummary) []engine.StepSummary {
	agents := make([]engine.StepSummary, 0, len(steps))
	for _, step := range steps {
		if step.Type == workflow.TypeAgent {
			agents = append(agents, step)
		}
	}
	return agents
}

func layoutRun(call herdrCLI, run engine.Summary, self, dir, workspace string) error {
	argv := func(step engine.StepSummary) []string { return []string{self, "watch-step", dir, step.ID} }
	run.Steps = agentSteps(run.Steps)
	space := ""
	// Two panes per tab keeps the output readable even for long workflows.
	for i := 0; i < len(run.Steps); i += 2 {
		first := run.Steps[i]
		name := first.Name
		if i+1 < len(run.Steps) {
			name += " / " + run.Steps[i+1].Name
		}
		args := map[string]any{"folder": workspace, "argv": argv(first), "focus": false}
		command := "tab.new"
		if i == 0 {
			command = "space.new"
			args["name"], args["tab"] = herdrRunName(run.Title, run.ID), name
			args["machine"] = ""
		} else {
			args["space"], args["name"] = space, name
		}
		created, err := call.do(command, args)
		if err != nil {
			return err
		}
		if i == 0 {
			space = created.Space
			if space == "" {
				return fmt.Errorf("Herdr did not return a space ID")
			}
		}
		if i+1 >= len(run.Steps) {
			break
		}
		pane, err := call.firstPane(space, created.Tab)
		if err != nil {
			return err
		}
		second := run.Steps[i+1]
		split, err := call.do("pane.split", map[string]any{"pane": pane, "direction": "right", "argv": argv(second)})
		if err != nil {
			return err
		}
		for id, name := range map[string]string{pane: first.Name, split.Pane: second.Name} {
			if id != "" {
				_, _ = call.do("pane.rename", map[string]any{"pane": id, "name": name})
			}
		}
	}
	return nil
}

func (call herdrCLI) firstPane(spaceID, tabID string) (string, error) {
	var list struct {
		Spaces []struct {
			ID   string
			Tabs []struct {
				ID        string
				Terminals []struct{ Pane string }
			}
		}
	}
	out, err := call("ls")
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return "", err
	}
	for _, space := range list.Spaces {
		if space.ID == spaceID {
			for _, tab := range space.Tabs {
				if tab.ID == tabID && len(tab.Terminals) > 0 && tab.Terminals[0].Pane != "" {
					return tab.Terminals[0].Pane, nil
				}
			}
		}
	}
	return "", fmt.Errorf("could not find Herdr pane for tab %q", tabID)
}
