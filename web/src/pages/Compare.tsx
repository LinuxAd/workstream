import { GitCommitHorizontal, Play, Plus, Trophy, X } from "lucide-react";
import { useEffect, useState } from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router-dom";
import { ModelInput } from "../components/ModelInput";
import { type Repo, RepoPicker } from "../components/RepoPicker";
import { AutoTextarea, Button, Labelled, PageFailure, StatusBadge } from "../components/ui";
import { type AgentChoice, type Comparison, type ComparisonSummary, get, post, type Settings } from "../lib/api";
import { ago, duration, money, plural, tilde } from "../lib/format";
import { harnessLabel, harnessNames, modelChoices } from "../lib/harness";
import { useLoad, useStore, useTitle } from "../lib/store";

const caveat = "One comparison is weak evidence: results vary between runs, so repeat a task before trusting a pattern.";

/** Loads data, again when a run of a comparison (or of the given one) changes. */
function useComparisons<T>(path: string, group?: string) {
  const { listen } = useStore();
  const load = useLoad(() => get<T>(path), [path]);
  const { reload } = load;
  useEffect(
    () =>
      listen((u) => {
        if (!u || u.deleted || (u.run?.group && (!group || u.run.group === group))) reload();
      }),
    [listen, reload, group],
  );
  return load;
}

export function ComparePage() {
  const { data, error } = useLoad(async () => {
    const [settings, repos] = await Promise.all([get<Settings>("/settings"), get<Repo[]>("/repos")]);
    return { settings, repos };
  }, []);
  useTitle("Compare");
  if (error) return <PageFailure>{error}</PageFailure>;
  if (!data) return null;
  return <CompareForm {...data} />;
}

function CompareForm({ settings, repos }: { settings: Settings; repos: Repo[] }) {
  const navigate = useNavigate();
  const { attempt } = useStore();
  // Run again brings the earlier task with it.
  const earlier: { task?: string; check?: string; repo?: string } = useLocation().state ?? {};
  const [task, setTask] = useState(earlier.task ?? "");
  const [check, setCheck] = useState(earlier.check ?? "");
  const [repo, setRepo] = useState(earlier.repo ?? localStorage.getItem("last-repo") ?? "");
  const usual = settings.config.default_harness || "claude";
  const [rows, setRows] = useState<Required<AgentChoice>[]>(() => {
    const ladder = settings.config.ladder?.slice(0, 6) ?? [];
    const blank = { harness: usual, model: "" };
    return ladder.length >= 2 ? ladder : [...ladder, blank, blank].slice(0, 2);
  });
  const [cap, setCap] = useState(String(settings.config.run_budget_usd || ""));
  const { data: recent } = useComparisons<ComparisonSummary[]>("/compare");

  const blocked = !task.trim() ? "Describe the task" : !repo.trim() ? "Choose a repo" : null;
  const set = (i: number, row: Required<AgentChoice>) => setRows(rows.map((r, j) => (j === i ? row : r)));
  const start = () =>
    attempt(async () => {
      localStorage.setItem("last-repo", repo);
      const { id } = await post<{ id: string }>("/compare", { task, repo, check, contenders: rows, budget_usd: Number(cap) });
      navigate(`/compare/${id}`);
    });

  return (
    <div className="page">
      <header>
        <h1>Compare models</h1>
        <p className="lede">
          Give one task to several models at once, each in its own copy of the repo from the same commit. {caveat} Wins appear on the{" "}
          <Link to="/scoreboard">Scoreboard</Link>.
        </p>
      </header>
      <form
        className="panel improve"
        onSubmit={(e) => e.preventDefault()}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && !blocked) start();
        }}
      >
        <Labelled label="Task" required>
          <AutoTextarea value={task} onChange={(e) => setTask(e.target.value)} autoFocus />
        </Labelled>
        <RepoPicker repos={repos} value={repo} onChange={setRepo} />
        <Labelled label="Check command" help="Optional: run in each copy afterwards, to say whether the work passes, such as make test. Try it first: if it cannot run on this computer, every model fails.">
          <input value={check} onChange={(e) => setCheck(e.target.value)} spellCheck={false} />
        </Labelled>
        {rows.map((r, i) => (
          <div className="decision-fields" key={i}>
            <Labelled label={`Harness ${i + 1}`}>
              <select value={r.harness} onChange={(e) => set(i, { harness: e.target.value, model: "" })}>
                {harnessNames(settings.config, r.harness, settings.plugins).map((h) => (
                  <option key={h} value={h} disabled={!settings.found[h] && h !== r.harness}>
                    {harnessLabel(h, settings.plugins)}
                    {settings.found[h] ? "" : " (not installed)"}
                  </option>
                ))}
              </select>
            </Labelled>
            <Labelled label={`Model ${i + 1}`}>
              <ModelInput choices={modelChoices(settings.config, r.harness, settings.plugins)} value={r.model} onChange={(e) => set(i, { ...r, model: e.target.value })} placeholder="Harness default" />
            </Labelled>
            {rows.length > 2 && (
              <Button icon={X} tip="Remove this contender" onClick={() => setRows(rows.filter((_, j) => j !== i))}>
                Remove
              </Button>
            )}
          </div>
        ))}
        {rows.length < 6 && (
          <Button icon={Plus} tip="Add another contender" onClick={() => setRows([...rows, { harness: usual, model: "" }])}>
            Add a model
          </Button>
        )}
        <Labelled label="Spending cap for each run ($)" help="At API prices. Leave empty for no cap. Command harnesses report no cost, so the cap cannot see them.">
          <input type="number" min={0} step="any" value={cap} onChange={(e) => setCap(e.target.value)} placeholder="No cap" />
        </Labelled>
        <Button kind="primary" icon={Play} tip={blocked ?? "Start one run for each model"} disabled={!!blocked} onClick={start}>
          Compare
        </Button>
      </form>
      {!!recent?.length && (
        <section>
          <h2>Recent comparisons</h2>
          <ul>
            {recent.slice(0, 10).map((c) => (
              <li key={c.id}>
                <Link to={`/compare/${c.id}`}>{c.task.split("\n")[0]}</Link>{" "}
                <span className="muted">
                  {ago(c.created_at)}
                  {c.winner && ` · best: ${c.winner}`}
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}

export function ComparisonPage() {
  const { group } = useParams();
  const { attempt } = useStore();
  const navigate = useNavigate();
  const { data, error } = useComparisons<Comparison>(`/compare/${group}`, group);
  useTitle("Comparison");
  if (error) return <PageFailure>{error}</PageFailure>;
  if (!data) return null;
  const passing = data.contenders.filter((c) => c.passed);
  const cheapest = passing.length ? passing.reduce((a, b) => (b.cost_usd < a.cost_usd ? b : a)).run : null;

  return (
    <div className="page wide">
      <header>
        <h1>Comparison</h1>
        <p className="lede">{data.task}</p>
      </header>
      <p className="muted">
        {tilde(data.repo)} · {data.check ? <>check: <code>{data.check}</code></> : "no check command"}. {caveat}
      </p>
      <div className="table-scroll">
        <table className="scores">
          <thead>
            <tr>
              <th>Model</th>
              <th>Run</th>
              <th>Check</th>
              <th>Cost</th>
              <th>Time</th>
              <th>Tokens</th>
              <th>Turns</th>
              <th>Changes</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {data.contenders.map((c) => (
              <tr key={c.run}>
                <td>
                  {harnessLabel(c.harness)} · {c.model || "harness default"}
                  {c.models && <div className="muted">answered by {c.models.join(", ")}</div>}
                </td>
                <td>
                  <Link to={`/runs/${c.run}`}>
                    <StatusBadge status={c.status} />
                  </Link>
                  {c.error && <div className="muted">{c.error.split("\n")[0]}</div>}
                </td>
                <td>{c.passed === null ? "" : c.passed ? "Passed" : "Failed"}</td>
                <td>
                  {c.cost_usd ? money(c.cost_usd) : "$0.00"}
                  {c.run === cheapest && <div><strong>cheapest pass</strong></div>}
                </td>
                <td>{c.seconds ? duration(new Date(0).toISOString(), new Date(c.seconds * 1000).toISOString()) : ""}</td>
                <td>{c.tokens.toLocaleString("en-GB")}</td>
                <td>{c.turns || ""}</td>
                <td>{c.files === null ? "" : `${plural(c.files, "file")}, +${c.added} −${c.deleted}`}</td>
                <td>
                  <Button
                    kind={c.winner ? "primary" : undefined}
                    icon={Trophy}
                    tip={c.winner ? "Clear this choice" : "Record this as the best result"}
                    disabled={c.status === "running" || c.status === "waiting"}
                    onClick={() => attempt(() => post(`/compare/${group}/winner`, { run: c.winner ? "" : c.run }))}
                  >
                    Best
                  </Button>{" "}
                  {c.kept_commit ? (
                    <span className="muted" title={`Committed as ${c.kept_commit}`}>
                      Kept {c.kept_commit.slice(0, 7)}
                    </span>
                  ) : (
                    <Button
                      icon={GitCommitHorizontal}
                      tip={
                        c.status === "pending" || c.status === "running" || c.status === "waiting"
                          ? "Wait for the run to finish before keeping it"
                          : c.files === 0
                            ? "No changes to keep"
                            : "Commit these changes as a new commit on the repo's current branch"
                      }
                      disabled={c.status === "pending" || c.status === "running" || c.status === "waiting" || c.files === 0}
                      onClick={() => attempt(() => post(`/compare/${group}/keep`, { run: c.run }))}
                    >
                      Keep
                    </Button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p>
        <Button onClick={() => navigate("/compare", { state: { task: data.task, check: data.check, repo: data.repo } })}>Compare again</Button>{" "}
        <Link to="/compare">All comparisons</Link> · <Link to="/scoreboard">Scoreboard</Link>
      </p>
    </div>
  );
}
