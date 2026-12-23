package engine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

type inputCheck struct {
	Source   string
	Raw      string
	Resolved string
}

type preflightIssue struct {
	Source  string
	Path    string
	Problem string
	Detail  string
}

func collectInputChecks(def *workflow.Step, contract *workflow.Contract) ([]inputCheck, []preflightIssue) {
	var checks []inputCheck
	var invalid []preflightIssue
	seen := map[string]bool{}

	for _, raw := range def.Context {
		if workflow.IsFactoryPath(raw) {
			continue
		}
		if err := workflow.ValidateWorkingPath(raw); err != nil {
			invalid = append(invalid, preflightIssue{
				Source:  "context",
				Path:    raw,
				Problem: "invalid path",
				Detail:  err.Error(),
			})
			continue
		}
		resolved := filepath.ToSlash(filepath.Clean(raw))
		if seen[resolved] {
			continue
		}
		seen[resolved] = true
		checks = append(checks, inputCheck{
			Source:   "context",
			Raw:      raw,
			Resolved: resolved,
		})
	}

	if def.Contract != "" && contract != nil {
		source := "contract:" + def.Contract
		for _, raw := range contract.Inputs {
			if workflow.IsFactoryPath(raw) {
				continue
			}
			resolved, ok := workflow.ResolveContractInput(def.Contract, raw)
			if !ok {
				invalid = append(invalid, preflightIssue{
					Source:  source,
					Path:    raw,
					Problem: "invalid path",
				})
				continue
			}
			if seen[resolved] {
				continue
			}
			seen[resolved] = true
			checks = append(checks, inputCheck{
				Source:   source,
				Raw:      raw,
				Resolved: resolved,
			})
		}
	}

	return checks, invalid
}

func checkDirReadable(rootPath, dir string) error {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func checkInputs(ws workspace.Workspace, def *workflow.Step, contract *workflow.Contract) error {
	checks, issues := collectInputChecks(def, contract)

	for _, c := range checks {
		wantDir := strings.HasSuffix(c.Raw, "/")
		display := c.Resolved
		if wantDir {
			display += "/"
		}
		if err := workflow.ValidateWorkingPath(c.Resolved); err != nil {
			issues = append(issues, preflightIssue{
				Source:  c.Source,
				Path:    c.Raw,
				Problem: "invalid path",
				Detail:  err.Error(),
			})
			continue
		}
		info, err := ws.Stat(c.Resolved)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				issues = append(issues, preflightIssue{
					Source:  c.Source,
					Path:    display,
					Problem: "missing",
				})
			} else {
				issues = append(issues, preflightIssue{
					Source:  c.Source,
					Path:    display,
					Problem: "invalid path",
					Detail:  err.Error(),
				})
			}
			continue
		}
		if wantDir {
			if !info.IsDir() {
				issues = append(issues, preflightIssue{
					Source:  c.Source,
					Path:    display,
					Problem: "invalid path",
					Detail:  "expected a directory",
				})
				continue
			}
			if err := checkDirReadable(ws.Path, c.Resolved); err != nil {
				issues = append(issues, preflightIssue{
					Source:  c.Source,
					Path:    display,
					Problem: "invalid path",
					Detail:  err.Error(),
				})
			}
			continue
		}
		if info.IsDir() {
			issues = append(issues, preflightIssue{
				Source:  c.Source,
				Path:    display,
				Problem: "invalid path",
				Detail:  "is a directory (add a trailing / if intended)",
			})
			continue
		}
		if !info.Mode().IsRegular() {
			issues = append(issues, preflightIssue{
				Source:  c.Source,
				Path:    display,
				Problem: "invalid path",
				Detail:  "not a regular file",
			})
			continue
		}
		if info.Size() == 0 {
			issues = append(issues, preflightIssue{
				Source:  c.Source,
				Path:    display,
				Problem: "empty",
			})
		}
	}

	if len(issues) == 0 {
		return nil
	}

	var b strings.Builder
	for _, iss := range issues {
		fmt.Fprintf(&b, "\n- %s (%s, %s)", iss.Path, iss.Problem, iss.Source)
		if iss.Detail != "" {
			fmt.Fprintf(&b, ": %s", iss.Detail)
		}
	}
	return fmt.Errorf("%w:%s", errPreflight, b.String())
}
