package engine

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
)

// ContextSource accounts for one chunk of starting context sent to a step.
type ContextSource struct {
	Kind   string `json:"kind"` // system | reference | working | handover | contract | prompt | suffix | follow-up
	Label  string `json:"label"`
	Bytes  int    `json:"bytes"`
	Tokens int    `json:"tokens"` // deterministic estimate
}

// ContextManifest records what entered an attempt and what the agent read.
type ContextManifest struct {
	Sources     []ContextSource `json:"sources"`
	TotalBytes  int             `json:"total_bytes"`
	TotalTokens int             `json:"total_tokens"`
	// CountedTokens is TotalTokens without follow-ups, and is what the budget limits.
	CountedTokens int      `json:"counted_tokens"`
	BudgetTokens  int      `json:"budget_tokens,omitempty"`
	OverBudget    bool     `json:"over_budget,omitempty"`
	DeclaredRead  []string `json:"declared_read,omitempty"`
	DoNotLoad     []string `json:"do_not_load,omitempty"`
	ActualRead    []string `json:"actual_read,omitempty"`
	OutOfScope    []string `json:"out_of_scope,omitempty"`
	ForbiddenHit  []string `json:"forbidden_hit,omitempty"`
}

// EstimateTokens returns a deterministic rough token estimate (ceil(bytes / 4),
// zero for an empty string). It is not a model-specific token count.
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	return (len(text) + 3) / 4
}

func makeContextSource(kind, label, text string) ContextSource {
	return ContextSource{
		Kind:   kind,
		Label:  label,
		Bytes:  len(text),
		Tokens: EstimateTokens(text),
	}
}

// kindFollowUp is what an attempt is told about earlier ones. It is left out of
// the budget, which must not stop a fix or takeover for the work it builds on.
const kindFollowUp = "follow-up"

func buildManifest(sources []ContextSource, budgetTokens int, declaredRead, doNotLoad []string) *ContextManifest {
	m := &ContextManifest{
		Sources:      append([]ContextSource(nil), sources...),
		BudgetTokens: budgetTokens,
		DeclaredRead: append([]string(nil), declaredRead...),
		DoNotLoad:    append([]string(nil), doNotLoad...),
	}
	for _, s := range sources {
		m.TotalBytes += s.Bytes
		m.TotalTokens += s.Tokens
		if s.Kind != kindFollowUp {
			m.CountedTokens += s.Tokens
		}
	}
	m.OverBudget = budgetTokens > 0 && m.CountedTokens > budgetTokens
	return m
}

// attemptManifest accounts for every byte sent. Whatever sources do not cover is
// the attempt's follow-up.
func attemptManifest(system, prompt string, sources []ContextSource, budget int, declared, doNotLoad []string) *ContextManifest {
	all := append([]ContextSource{makeContextSource("system", "Workstream's instructions", system)}, sources...)
	rest := len(prompt)
	for _, s := range sources {
		rest -= s.Bytes
	}
	if rest > 0 {
		all = append(all, ContextSource{Kind: kindFollowUp, Label: "earlier attempts", Bytes: rest, Tokens: (rest + 3) / 4})
	}
	return buildManifest(all, budget, declared, doNotLoad)
}

// declaredReads lists what a step says it reads. It is empty unless the step
// names workspace files, as house rules alone do not limit what a step reads.
// The files it is given or must write come with them.
func declaredReads(def *workflow.Step, contract *workflow.Contract) []string {
	checks, _ := collectInputChecks(def, contract)
	if len(checks) == 0 {
		return nil
	}
	out := make([]string, 0, len(checks))
	for _, c := range checks {
		display := c.Resolved
		if strings.HasSuffix(c.Raw, "/") {
			display += "/"
		}
		out = append(out, display)
	}
	for _, p := range def.Context {
		if workflow.IsFactoryPath(p) {
			out = append(out, expandHome(p))
		}
	}
	return mergeStrings(out, append([]string{def.Contract, def.CheckFile}, def.Produces...))
}

func formatBudgetSummary(m *ContextManifest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "the starting context is about %d tokens, over its budget of %d:", m.CountedTokens, m.BudgetTokens)
	for _, s := range m.Sources {
		if s.Kind != kindFollowUp {
			fmt.Fprintf(&b, "\n- %s (%s): %d", s.Label, s.Kind, s.Tokens)
		}
	}
	return b.String()
}

// extractActualReads returns unique normalised paths directly read by the
// agent from recorded harness tool events, preserving first-seen order.
// Broad search tools (Grep/Glob) are ignored to avoid noisy false positives.
func extractActualReads(events []harness.Event, workspaceDir string) []string {
	seen := map[string]bool{}
	var out []string
	for _, ev := range events {
		if ev.Kind != harness.KindTool || !strings.EqualFold(ev.Tool, "read") {
			continue
		}
		raw := parseReadPath(ev.Detail)
		if raw == "" {
			continue
		}
		norm := normaliseReadPath(raw, workspaceDir)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

func parseReadPath(detail string) string {
	if strings.TrimSpace(detail) == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(detail), &m); err != nil {
		return ""
	}
	for _, k := range []string{"file_path", "path"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func normaliseReadPath(raw, workspaceDir string) string {
	if filepath.IsAbs(raw) && workspaceDir != "" {
		dirs := []string{workspaceDir}
		// An agent may report the folder by its real path, as with /tmp on a Mac.
		if real, err := filepath.EvalSymlinks(workspaceDir); err == nil {
			dirs = append(dirs, real)
		}
		for _, dir := range dirs {
			if rel, err := filepath.Rel(dir, raw); err == nil && filepath.IsLocal(rel) {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.ToSlash(filepath.Clean(raw))
}

// computeDrift checks manifest.ActualRead against manifest.DoNotLoad and
// manifest.DeclaredRead, updating ForbiddenHit and OutOfScope in place.
func computeDrift(manifest *ContextManifest) {
	if manifest == nil {
		return
	}
	manifest.ForbiddenHit = nil
	manifest.OutOfScope = nil
	for _, actual := range manifest.ActualRead {
		for _, rule := range manifest.DoNotLoad {
			if matchPathRule(actual, rule) {
				manifest.ForbiddenHit = append(manifest.ForbiddenHit, actual)
				break
			}
		}
		if len(manifest.DeclaredRead) > 0 {
			allowed := false
			for _, rule := range manifest.DeclaredRead {
				if matchPathRule(actual, rule) {
					allowed = true
					break
				}
			}
			if !allowed {
				manifest.OutOfScope = append(manifest.OutOfScope, actual)
			}
		}
	}
}

func matchPathRule(actual, rule string) bool {
	if rule == "" {
		return false
	}
	rule = expandHome(rule)
	actualNorm := filepath.ToSlash(filepath.Clean(actual))
	if strings.ContainsAny(rule, "*?[") {
		ruleNorm := filepath.ToSlash(filepath.Clean(rule))
		if ok, err := path.Match(ruleNorm, actualNorm); err == nil && ok {
			return true
		}
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSuffix(rule, "/")))
	if actualNorm == clean || clean == "." && filepath.IsLocal(actual) {
		return true
	}
	return strings.HasPrefix(actualNorm, clean+"/")
}
