package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// openTerminal opens a .command file, which macOS runs in the user's terminal.
func (s *Server) openTerminal(dir string, argv []string) error {
	p, err := terminalScript(s.Config.Home, dir, argv)
	if err != nil {
		return err
	}
	if err := run(exec.Command(opener(), p)); err != nil {
		os.Remove(p)
		return err
	}
	return nil
}

func terminalScript(home, dir string, argv []string) (string, error) {
	line := `exec "$SHELL" -l`
	if len(argv) != 0 {
		quoted := make([]string, len(argv))
		for i, arg := range argv {
			quoted[i] = shellQuote(arg)
		}
		line = "exec " + strings.Join(quoted, " ")
	}
	f, err := os.CreateTemp(home, "open-*.command")
	if err != nil {
		return "", err
	}
	p := f.Name()
	// The opener can return before Terminal reads the file. Remove it from
	// inside the script, once bash has opened it.
	_, writeErr := fmt.Fprintf(f, "#!/bin/bash -l\n/bin/rm -f -- %s\ncd -- %s && %s\n", shellQuote(p), shellQuote(dir), line)
	if err := errors.Join(writeErr, f.Chmod(0o700), f.Close()); err != nil {
		os.Remove(p)
		return "", err
	}
	return p, nil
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
