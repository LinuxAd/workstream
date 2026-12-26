import { useState } from "react";
import { Link } from "react-router-dom";
import { Empty, Labelled, PageFailure } from "../components/ui";
import { get } from "../lib/api";
import { duration, money } from "../lib/format";
import { harnessLabel } from "../lib/harness";
import { fewRuns, filterScores, heldShare, scoreRows, type Score, type ScoreFilter, type ScoreRow } from "../lib/scores";
import { useLoad, useTitle } from "../lib/store";

const cost = (usd: number) => (usd === 0 ? "$0.00" : money(usd));
const seconds = (s: number) => duration(new Date(0).toISOString(), new Date(s * 1000).toISOString());
const share = (r: ScoreRow) => {
  const held = heldShare(r);
  return held === undefined ? "" : `${Math.round(held * 100)}%`;
};
const distinct = (values: (string | undefined)[]) => [...new Set(values.filter((v): v is string => !!v))].sort();

export function ScoreboardPage() {
  const [filter, setFilter] = useState<ScoreFilter>({ days: 30, job: "", repo: "" });
  const { data: scores, error } = useLoad(() => get<Score[]>("/scores"), []);
  useTitle("Scoreboard");
  if (error) return <PageFailure>{error}</PageFailure>;
  if (!scores) return null;
  const rows = scoreRows(filterScores(scores, filter));
  const select = (label: string, key: "job" | "repo", all: string) => (
    <Labelled label={label}>
      <select value={filter[key]} onChange={(e) => setFilter({ ...filter, [key]: e.target.value })}>
        <option value="">{all}</option>
        {distinct(scores.map((s) => s[key])).map((v) => (
          <option key={v}>{v}</option>
        ))}
      </select>
    </Labelled>
  );
  return (
    <div className="page wide">
      <header className="page-head">
        <h1>Scoreboard</h1>
        <Link to="/compare">Compare models</Link>
      </header>
      <p className="muted">
        How each model has done across all runs. <strong>Held</strong> means the work passed a later check or handoff, or the attempt was itself a
        judgement. <strong>Unchecked</strong> means nothing went on to check it, so it counts neither for nor against the model.{" "}
        <strong>Reworked</strong> means a later check or reviewer rejected it. <strong>Failed</strong> means the attempt itself
        stopped with an error. Claude Code costs are nominal on a subscription.
      </p>
      <div className="grid">
        <Labelled label="Period">
          <select value={filter.days} onChange={(e) => setFilter({ ...filter, days: Number(e.target.value) })}>
            <option value={7}>Last 7 days</option>
            <option value={30}>Last 30 days</option>
            <option value={90}>Last 90 days</option>
            <option value={0}>All time</option>
          </select>
        </Labelled>
        {select("Job", "job", "All jobs")}
        {select("Repo", "repo", "All repos")}
      </div>
      {rows.length === 0 ? (
        <Empty title="No agent attempts to show">
          <p>Run a workflow with an agent step, or widen the filters.</p>
        </Empty>
      ) : (
        <div className="table-scroll">
          <table className="scores">
            <thead>
              <tr>
                <th>Model</th>
                <th>Attempts</th>
                <th>Held</th>
                <th>Unchecked</th>
                <th>Failed</th>
                <th title="Cost of all but unchecked attempts, divided by held results">Cost per held</th>
                <th>Median cost</th>
                <th>Median time</th>
                <th>Comparison wins</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={`${r.harness}\n${r.model}`}>
                  <td>
                    {harnessLabel(r.harness)} · {r.model || "harness default"}
                    {r.models.length > 0 && (
                      <details className="muted">
                        <summary>answered by {r.models.length}</summary>
                        {r.models.join(", ")}
                      </details>
                    )}
                  </td>
                  <td>
                    {r.attempts}
                    {r.attempts < fewRuns && <div className="muted">few runs</div>}
                  </td>
                  <td>
                    {share(r)} <span className="muted">{r.held}/{r.attempts - r.unchecked}</span>
                  </td>
                  <td>{r.unchecked || ""}</td>
                  <td>{r.failed.map(([c, n]) => `${c.replace("_", " ")} ${n}`).join(", ")}</td>
                  <td>
                    <strong>{r.costPerHeld === undefined ? "none held" : cost(r.costPerHeld)}</strong>
                  </td>
                  <td>{cost(r.medianCost)}</td>
                  <td>{seconds(r.medianSeconds)}</td>
                  <td>{r.wins || ""}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
