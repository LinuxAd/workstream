import { Lightbulb, Pin, Plus } from "lucide-react";
import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Button, CategoryGroups, ConfirmButton, Empty, Failure, StatusBadge } from "../components/ui";
import { del, get, post, type RunSummary } from "../lib/api";
import { ago, duration, money, plural, tilde } from "../lib/format";
import { harnessLabel, modelSummary } from "../lib/harness";
import { useClock, useLoad, useStore, useTitle } from "../lib/store";

function headline(r: RunSummary): string {
  const at = r.steps.find((s) => s.status === r.status);
  if (r.status === "waiting") return at?.asking ? `${at.name} has a question for you` : at?.name ?? "";
  if (r.status === "running") return r.steps.filter((s) => s.status === "running").map((s) => s.name).join(", ");
  if (r.status === "failed") return `${at?.name}: ${at?.error}`;
  return "";
}

function Progress({ run }: { run: RunSummary }) {
  return (
    <span className="progress" aria-hidden>
      {run.steps.map((s) => {
        const model = modelSummary(s);
        const title = s.name + (s.harness ? ` · ${harnessLabel(s.harness)}` : '') +
          (model.text && model.text !== "harness default" ? ` · ${model.text}` : '');
        return <i key={s.id} className={s.status} title={title} />;
      })}
    </span>
  );
}

export function RunRow({ run, now }: { run: RunSummary; now: number }) {
  const { attempt } = useStore();
  const line = headline(run);
  return (
    <div className={`run-row ${run.status}`}>
      <Link to={`/runs/${run.id}`} className="run-link">
        <div className="run-main">
          <strong>{run.title}</strong>
          <span className="muted">
            {run.workflow}
            {run.project && ` in ${tilde(run.project)}`}
          </span>
          {line && <span className="run-line">{line}</span>}
          {!!run.suggestions && (
            <span className="muted run-suggestions">
              <Lightbulb size={13} /> {plural(run.suggestions, "suggestion")} to improve this workflow
            </span>
          )}
        </div>
        <Progress run={run} />
        <div className="run-side">
          <StatusBadge status={run.status} />
          <span className="muted">
            {run.status === "running" ? duration(run.created_at, undefined, now) : ago(run.updated_at, now)}
            {run.cost_usd > 0 && ` · ${money(run.cost_usd)}`}
          </span>
        </div>
      </Link>
      <Button
        kind="quiet"
        icon={Pin}
        className={`run-pin ${run.pinned ? "pinned" : ""}`}
        aria-label={run.pinned ? "Unpin run" : "Pin run"}
        aria-pressed={!!run.pinned}
        tip={run.pinned ? "Unpin this run so it follows the normal history limit" : "Pin this run so it stays in the runs list"}
        onClick={() => attempt(() => post(`/runs/${run.id}/pin`, { pinned: !run.pinned }))}
      />
    </div>
  );
}

type Schedule = {
  id: string;
  name: string;
  kind: "once" | "cron";
  cron?: string;
  next_run_at?: string;
  last_run_id?: string;
  last_error?: string;
};

function ScheduledRuns() {
  const { attempt } = useStore();
  const { data, error, reload } = useLoad(() => get<Schedule[]>("/schedules"), []);
  useEffect(() => {
    const timer = setInterval(reload, 15000);
    return () => clearInterval(timer);
  }, [reload]);
  if (error) return <Failure>Could not load scheduled runs: {error}</Failure>;
  if (!data?.length) return null;
  return (
    <section className="group">
      <h2>Scheduled runs</h2>
      <div className="cards">
        {data.map((s) => (
          <article key={s.id} className="card">
            <h3>{s.name}</h3>
            {s.kind === "cron" && s.cron && <p>Cron: <code>{s.cron}</code></p>}
            {s.next_run_at && <p>Next run: {new Date(s.next_run_at).toLocaleString([], { dateStyle: "medium", timeStyle: "short" })}</p>}
            {s.last_error && <Failure>Last launch: {s.last_error}</Failure>}
            <footer>
              {s.last_run_id && <Link to={`/runs/${s.last_run_id}`}>Last run</Link>}
              <ConfirmButton confirm="Remove schedule?" onClick={() => attempt(async () => {
                await del(`/schedules/${s.id}`);
                await reload();
              }, "Schedule removed")}>
                {s.next_run_at ? "Cancel schedule" : "Remove"}
              </ConfirmButton>
            </footer>
          </article>
        ))}
      </div>
    </section>
  );
}

export function RunsPage() {
  const { runs } = useStore();
  const [limit, setLimit] = useState(20);
  const navigate = useNavigate();
  const now = useClock(true);
  useTitle("Runs");
  if (!runs) return null;
  const groups: [string, RunSummary[]][] = [
    ["Your turn", runs.filter((r) => r.status === "waiting")],
    ["Running", runs.filter((r) => r.status === "running")],
    ["Pinned", runs.filter((r) => r.pinned && r.status !== "waiting" && r.status !== "running")],
    ["Finished", runs.filter((r) => !r.pinned && r.status !== "waiting" && r.status !== "running")],
  ];
  return (
    <div className="page">
      <header className="page-head">
        <h1>Runs</h1>
        <Button kind="primary" icon={Plus} tip="Choose a workflow to run" onClick={() => navigate("/workflows")}>
          Start a run
        </Button>
      </header>
      <ScheduledRuns />
      {runs.length === 0 && (
        <Empty title="Nothing has run yet">
          <p>Pick a workflow and give it something to do. “Take the tour” shows how handoffs work in about two minutes.</p>
          <Link to="/workflows">Choose a workflow</Link>
        </Empty>
      )}
      {groups.map(
        ([title, list]) =>
          list.length > 0 && (
            <section key={title} className="group">
              <h2>{title}</h2>
              <CategoryGroups items={list.slice(0, title === "Finished" ? limit : undefined)} categoryOf={(r) => r.category}>
                {(items) => items.map((r) => <RunRow key={r.id} run={r} now={now} />)}
              </CategoryGroups>
              {title === "Finished" && list.length > limit && (
                <Button kind="quiet" onClick={() => setLimit(limit + 50)}>
                  Show more
                </Button>
              )}
            </section>
          ),
      )}
    </div>
  );
}
