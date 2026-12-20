// Package cli runs and unblocks workflows from a terminal. It is a client of
// the same HTTP API as the web page, so it needs the app to be running.
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/LinuxAd/workstream/internal/engine"
)

// UsageError is a command used wrongly, as opposed to a request that failed.
type UsageError string

func (e UsageError) Error() string { return string(e) }

// Commands lists what Run handles, for the caller to route on.
var Commands = []string{"runs", "show", "start", "approve", "revise", "answer", "cancel"}

const (
	usageRuns    = "workstream runs [--needs-you] [--json]"
	usageShow    = "workstream show <run> [--json]"
	usageStart   = "workstream start <source>/<workflow> [--repo path] [--harness name] [--input k=v]..."
	usageApprove = "workstream approve <run> <step> [message]"
	usageRevise  = "workstream revise <run> <step> <message>"
	usageAnswer  = "workstream answer <run> <step> <message>"
	usageCancel  = "workstream cancel <run>"
)

// Run performs one command against the Workstream at base. A run is named by
// its id, or by any start or end of it that only one run has.
func Run(args []string, out io.Writer, base string) error {
	if len(args) == 0 {
		return UsageError("usage: workstream <command>")
	}
	c := client{base: strings.TrimRight(base, "/")}
	command, args := args[0], args[1:]
	switch command {
	case "runs":
		return c.runs(out, args)
	case "show":
		return c.show(out, args)
	case "start":
		return c.start(out, args)
	case "approve":
		return c.message(args, usageApprove, "approve", false)
	case "revise":
		return c.message(args, usageRevise, "revise", true)
	case "answer":
		return c.message(args, usageAnswer, "answer", true)
	case "cancel":
		return c.cancel(args)
	}
	return UsageError("unknown command " + command)
}

func (c client) runs(out io.Writer, args []string) error {
	fs := flag.NewFlagSet("runs", flag.ContinueOnError)
	needsYou := fs.Bool("needs-you", false, "only runs waiting for you")
	asJSON := fs.Bool("json", false, "print the server's JSON")
	if pos, err := parseFlags(fs, args, usageRuns); err != nil {
		return err
	} else if len(pos) > 0 {
		return UsageError("usage: " + usageRuns)
	}
	body, err := c.do(http.MethodGet, "/api/runs", nil)
	if err != nil {
		return err
	}
	var raw []json.RawMessage
	var runs []engine.Summary
	if err := json.Unmarshal(body, &raw); err != nil {
		return err
	}
	if err := json.Unmarshal(body, &runs); err != nil {
		return err
	}
	if *needsYou {
		var keep []json.RawMessage
		var waiting []engine.Summary
		for i, r := range runs {
			if r.Status == engine.Waiting {
				keep, waiting = append(keep, raw[i]), append(waiting, r)
			}
		}
		raw, runs = keep, waiting
	}
	if *asJSON {
		if !*needsYou {
			_, err = out.Write(body)
			return err
		}
		if raw == nil {
			raw = []json.RawMessage{}
		}
		return json.NewEncoder(out).Encode(raw)
	}
	if len(runs) == 0 {
		if *needsYou {
			fmt.Fprintln(out, "Nothing needs you.")
		} else {
			fmt.Fprintln(out, "No runs.")
		}
		return nil
	}
	for _, r := range runs {
		if !*needsYou {
			fmt.Fprintf(out, "%s  %s  %s\n", r.ID, r.Status, oneLine(r.Title))
			continue
		}
		for _, s := range r.Steps {
			if s.Status == engine.Waiting {
				fmt.Fprintf(out, "%s  %s  %s\n", r.ID, oneLine(s.ID), oneLine(r.Title))
			}
		}
	}
	return nil
}

func (c client) show(out io.Writer, args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the server's JSON")
	pos, err := parseFlags(fs, args, usageShow)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return UsageError("usage: " + usageShow)
	}
	id, err := c.resolve(pos[0])
	if err != nil {
		return err
	}
	body, err := c.run(id)
	if err != nil {
		return err
	}
	if *asJSON {
		_, err = out.Write(body)
		return err
	}
	var run engine.Run
	if err := json.Unmarshal(body, &run); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s\n%s  %s  %s\n\n", oneLine(run.Title), run.ID, oneLine(run.WorkflowID), run.Status)
	width := 0
	for _, def := range run.Workflow.Steps {
		width = max(width, len(oneLine(def.ID)))
	}
	for _, def := range run.Workflow.Steps {
		step := run.Steps[def.ID]
		fmt.Fprintf(out, "%-*s  %s\n", width, oneLine(def.ID), step.Status)
		if step.Error != "" {
			fmt.Fprintf(out, "    error: %s\n", oneLine(step.Error))
		}
		if step.Status != engine.Waiting {
			continue
		}
		if ask := strings.TrimSpace(engine.TerminalText(run.Ask(def.ID))); ask != "" {
			fmt.Fprintln(out, "    "+strings.ReplaceAll(ask, "\n", "\n    "))
		}
		if len(def.Fields) > 0 {
			fmt.Fprintln(out, "    "+engine.FormNotice(c.base, run.ID))
		}
	}
	return nil
}

func (c client) start(out io.Writer, args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	repo := fs.String("repo", "", "repo to work in")
	harness := fs.String("harness", "", "harness for steps that do not name one")
	inputs := map[string]string{}
	fs.Var(inputFlag(inputs), "input", "an input, as key=value; repeat for more")
	pos, err := parseFlags(fs, args, usageStart)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return UsageError("usage: " + usageStart)
	}
	source, name, ok := strings.Cut(pos[0], "/")
	if !ok || source == "" || name == "" {
		return UsageError("usage: " + usageStart)
	}
	req := struct {
		Source  string            `json:"source"`
		Name    string            `json:"name"`
		Repo    string            `json:"repo,omitempty"`
		Harness string            `json:"harness,omitempty"`
		Inputs  map[string]string `json:"inputs,omitempty"`
	}{Source: source, Name: name, Harness: *harness, Inputs: inputs}
	if *repo != "" {
		// The server has its own working directory, so it needs a full path.
		if req.Repo, err = filepath.Abs(*repo); err != nil {
			return err
		}
	}
	body, err := c.do(http.MethodPost, "/api/runs", req)
	if err != nil {
		return err
	}
	var started struct{ ID string }
	if err := json.Unmarshal(body, &started); err != nil {
		return err
	}
	fmt.Fprintln(out, started.ID)
	return nil
}

// message sends approve, revise or answer. Whatever follows the step is the
// message, so it can be written without quotes.
func (c client) message(args []string, usage, action string, required bool) error {
	if len(args) < 2 {
		return UsageError("usage: " + usage)
	}
	text := strings.Join(args[2:], " ")
	if required && strings.TrimSpace(text) == "" {
		return UsageError("Say what to send. usage: " + usage)
	}
	id, err := c.resolve(args[0])
	if err != nil {
		return err
	}
	var req any = struct {
		Text string `json:"text"`
	}{text}
	if action == "approve" {
		body, err := c.run(id)
		if err != nil {
			return err
		}
		var run engine.Run
		if err := json.Unmarshal(body, &run); err != nil {
			return err
		}
		if def := run.Workflow.Step(args[1]); def != nil && len(def.Fields) > 0 {
			return errors.New(engine.FormNotice(c.base, id))
		}
		// What the page sends when you approve a handoff without a form.
		req = struct {
			Text   string            `json:"text"`
			Fields map[string]string `json:"fields"`
		}{text, map[string]string{}}
	}
	_, err = c.do(http.MethodPost, "/api/runs/"+url.PathEscape(id)+"/steps/"+url.PathEscape(args[1])+"/"+action, req)
	return err
}

func (c client) cancel(args []string) error {
	if len(args) != 1 {
		return UsageError("usage: " + usageCancel)
	}
	id, err := c.resolve(args[0])
	if err != nil {
		return err
	}
	_, err = c.do(http.MethodPost, "/api/runs/"+url.PathEscape(id)+"/cancel", struct{}{})
	return err
}

// run fetches one run, as the server's JSON.
func (c client) run(id string) ([]byte, error) {
	return c.do(http.MethodGet, "/api/runs/"+url.PathEscape(id), nil)
}

// resolve turns an id, or the start or end of one, into a run's id.
func (c client) resolve(ref string) (string, error) {
	body, err := c.do(http.MethodGet, "/api/runs", nil)
	if err != nil {
		return "", err
	}
	var runs []engine.Summary
	if err := json.Unmarshal(body, &runs); err != nil {
		return "", err
	}
	var ids, described []string
	for _, r := range runs {
		if r.ID == ref {
			return r.ID, nil
		}
		if ref != "" && (strings.HasPrefix(r.ID, ref) || strings.HasSuffix(r.ID, ref)) {
			ids = append(ids, r.ID)
			described = append(described, fmt.Sprintf("%s (%s)", r.ID, oneLine(r.Title)))
		}
	}
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("There is no run matching %q", ref)
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("%q matches several runs: %s", ref, strings.Join(described, ", "))
}

// parseFlags reads flags from anywhere in args, as the usage lines write
// them, and returns the other arguments in order.
func parseFlags(fs *flag.FlagSet, args []string, usage string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, UsageError(fmt.Sprintf("%v. usage: %s", err, usage))
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional, args = append(positional, fs.Arg(0)), fs.Args()[1:]
	}
}

// inputFlag collects repeated --input key=value flags.
type inputFlag map[string]string

func (f inputFlag) String() string { return "" }

func (f inputFlag) Set(v string) error {
	key, value, ok := strings.Cut(v, "=")
	if !ok || key == "" {
		return fmt.Errorf("%q is not key=value", v)
	}
	f[key] = value
	return nil
}

type client struct{ base string }

// do sends one request and returns the body. Any failure becomes one line of
// text a person can act on.
func (c client) do(method, path string, in any) ([]byte, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return nil, fmt.Errorf("Workstream is not running at %s", c.base)
	} else if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		var failure struct{ Error string }
		if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
			return nil, errors.New(oneLine(failure.Error))
		}
		return nil, fmt.Errorf("The server replied %s: %s", resp.Status, oneLine(string(data)))
	}
	return data, nil
}

// oneLine makes text from a run safe and short to print on a single line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(engine.TerminalText(s)), " ")
}
