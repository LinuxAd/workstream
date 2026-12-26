package server

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LinuxAd/workstream/internal/engine"
)

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// labels formats name and value pairs for the Prometheus text format.
func labels(pairs ...string) string {
	var out []string
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, pairs[i]+`="`+labelEscaper.Replace(pairs[i+1])+`"`)
	}
	return "{" + strings.Join(out, ",") + "}"
}

// metrics reports the scores and current runs in the Prometheus text format.
// Like the scores, it holds no prompt, output or path.
func (s *Server) metrics(w http.ResponseWriter, _ *http.Request) {
	scores, err := s.Engine.Scores(time.Time{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	attempts, failures := map[string]float64{}, map[string]float64{}
	cost, tokens, seconds := map[string]float64{}, map[string]float64{}, map[string]float64{}
	for _, sc := range scores {
		agent := []string{"harness", sc.Harness, "model", cmp.Or(sc.Model, "default"), "workflow", sc.Workflow}
		l := labels(agent...)
		cost[l] += sc.CostUSD
		tokens[l] += float64(sc.Tokens)
		seconds[l] += sc.Seconds
		// All of them, so that none disappears when a check changes an outcome.
		for _, outcome := range []string{"held", "unchecked", "reworked", "failed"} {
			attempts[labels(append(agent, "outcome", outcome)...)] += 0
		}
		attempts[labels(append(agent, "outcome", sc.Outcome)...)]++
		if sc.Class != "" {
			failures[labels(append(agent, "class", sc.Class)...)]++
		}
	}
	runs := map[string]float64{}
	// Always present, so that a graph shows 0 rather than a gap.
	for _, st := range []engine.Status{engine.Running, engine.Waiting, engine.Succeeded, engine.Failed, engine.Cancelled} {
		runs[labels("status", string(st))] = 0
	}
	for _, r := range s.Engine.List() {
		runs[labels("status", string(r.Status))]++
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	for _, m := range []struct {
		name, kind, help string
		values           map[string]float64
	}{
		{"workstream_runs", "gauge", "Runs that have not been deleted, by status.", runs},
		// A gauge, because a later check can turn held work into reworked.
		{"workstream_attempts", "gauge", "Finished agent attempts by outcome: held, reworked or failed.", attempts},
		{"workstream_failures_total", "counter", "Agent attempts that ended with an error, by kind of error.", failures},
		{"workstream_cost_usd_total", "counter", "Cost of finished agent attempts, at API prices.", cost},
		{"workstream_tokens_total", "counter", "Tokens used by finished agent attempts, cached ones included.", tokens},
		{"workstream_attempt_seconds_total", "counter", "Time taken by finished agent attempts.", seconds},
	} {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", m.name, m.help, m.name, m.kind)
		for _, l := range slices.Sorted(maps.Keys(m.values)) {
			fmt.Fprintf(w, "%s%s %s\n", m.name, l, strconv.FormatFloat(m.values[l], 'f', -1, 64))
		}
	}
}
