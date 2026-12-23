package workflow

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Contract is a parsed stage contract file (such as stage-CONTEXT.md).
type Contract struct {
	Path      string   `json:"path"`
	Text      string   `json:"text"`
	Inputs    []string `json:"inputs,omitempty"`
	DoNotLoad []string `json:"do_not_load,omitempty"`
}

var backtickToken = regexp.MustCompile("`([^`]+)`")

// ParseContract extracts working/reference input paths from list items under
// "## Inputs" and any "Do NOT load:" entries from a contract markdown file.
func ParseContract(path, text string) Contract {
	c := Contract{Path: path, Text: text}
	inInputs := false
	seenInputs := map[string]bool{}
	seenDoNotLoad := map[string]bool{}

	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))

		if strings.HasPrefix(line, "## ") {
			heading := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			inInputs = strings.EqualFold(heading, "Inputs")
			continue
		}

		if inInputs && isMarkdownListItem(line) {
			for _, m := range backtickToken.FindAllStringSubmatch(line, -1) {
				tok := strings.TrimSpace(m[1])
				if ignoreContractToken(tok) || seenInputs[tok] {
					continue
				}
				seenInputs[tok] = true
				c.Inputs = append(c.Inputs, tok)
			}
		}

		if len(line) >= len("do not load:") && strings.EqualFold(line[:len("do not load:")], "do not load:") {
			rest := strings.TrimSpace(line[len("do not load:"):])
			rest = strings.TrimSuffix(rest, ".")
			for _, part := range strings.Split(rest, ",") {
				entry := strings.TrimSpace(part)
				if entry == "" || seenDoNotLoad[entry] {
					continue
				}
				seenDoNotLoad[entry] = true
				c.DoNotLoad = append(c.DoNotLoad, entry)
			}
		}
	}

	return c
}

func isMarkdownListItem(line string) bool {
	return strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")
}

func ignoreContractToken(tok string) bool {
	if tok == "" {
		return true
	}
	if strings.Contains(tok, "://") {
		return true
	}
	if strings.HasPrefix(tok, "#") {
		return true
	}
	if strings.Contains(tok, "{") || strings.Contains(tok, "}") {
		return true
	}
	return false
}

// ResolveContractInput resolves an input path referenced in contractPath.
// It tries relative to the contract's directory first, then relative to the
// workspace root, rejecting paths that escape the workspace or enter .git/.
func ResolveContractInput(contractPath, input string) (string, bool) {
	if ignoreContractToken(input) || filepath.IsAbs(input) || strings.HasPrefix(input, "~/") {
		return "", false
	}

	dir := filepath.Dir(filepath.FromSlash(contractPath))
	rel := filepath.Join(dir, filepath.FromSlash(input))
	if ValidateWorkingPath(rel) == nil {
		return filepath.ToSlash(filepath.Clean(rel)), true
	}

	rootRel := filepath.Clean(filepath.FromSlash(input))
	if ValidateWorkingPath(rootRel) == nil {
		return filepath.ToSlash(rootRel), true
	}

	return "", false
}

// ParseCheckFile reads a disk-backed check verdict file. Leading blank lines
// are ignored; the first non-empty line must be "pass", "fail", or "fail: <reason>"
// (case-insensitive).
func ParseCheckFile(text string) (pass bool, reason string, err error) {
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		switch {
		case lower == "pass":
			return true, "", nil
		case lower == "fail":
			return false, "", nil
		case strings.HasPrefix(lower, "fail:"):
			return false, strings.TrimSpace(line[len("fail:"):]), nil
		default:
			return false, "", fmt.Errorf("malformed check verdict %q (expected \"pass\" or \"fail: <reason>\")", line)
		}
	}
	return false, "", errors.New("check file is empty")
}
