package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// openTerminal opens a .command file, which macOS runs in the user's terminal.
func (s *Server) openTerminal(dir string, argv []string) error {
	line := `exec "$SHELL" -l`
	if argv != nil {
		line = "exec " + strings.Join(argv, " ")
	}
	p := filepath.Join(s.Config.Home, "open.command")
	if err := os.WriteFile(p, []byte("#!/bin/bash -l\ncd "+shellQuote(dir)+" && "+line+"\n"), 0o700); err != nil {
		return err
	}
	return run(exec.Command(opener(), p))
}

func findHerdr() (string, error) {
	return find("herdr-app", "Herdr is not installed. Install it, or choose another terminal in Settings")
}

// openHerdr uses the run's output space if present, or a shared folder space.
func openHerdr(dir, title, runID, tab string, argv []string) error {
	bin, err := findHerdr()
	if err != nil {
		return err
	}
	// Also brings a window that is already open to the front.
	if err := run(exec.Command(opener(), "-a", "Herdr")); err != nil {
		return err
	}
	var list struct {
		Spaces []struct {
			ID      string  `json:"id"`
			Name    string  `json:"name"`
			Folder  string  `json:"folder"`
			Machine *string `json:"machine"`
		} `json:"spaces"`
	}
	// The window answers once it has finished opening.
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		out, err := exec.Command(bin, "ls").Output()
		if err == nil {
			if err := json.Unmarshal(out, &list); err != nil {
				return fmt.Errorf("Herdr gave an answer that could not be read: %w", err)
			}
			break
		}
		if time.Now().After(end) {
			return errors.New("Herdr did not open in time. Try again once its window is showing")
		}
	}

	args := map[string]any{"folder": dir}
	if argv != nil {
		args["argv"] = argv
	}
	command, space := "space.new", ""
	for _, sp := range list.Spaces {
		if sp.Folder != dir || sp.Machine != nil {
			continue
		}
		if sp.Name == herdrRunName(title, runID) {
			space = sp.ID
			break
		}
		if space == "" && !strings.HasPrefix(sp.Name, herdrRunPrefix) {
			space = sp.ID
		}
	}
	if space != "" {
		if argv == nil {
			command, args = "space.select", map[string]any{"id": space}
		} else {
			command = "tab.new"
			args["space"], args["name"] = space, tab
		}
	}
	if command == "space.new" {
		args["name"], args["tab"] = title, tab
	}
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	return run(exec.Command(bin, "do", command, string(b)))
}

func run(cmd *exec.Cmd) error {
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Could not open it: %s", strings.TrimSpace(string(out)+" "+err.Error()))
	}
	return nil
}
