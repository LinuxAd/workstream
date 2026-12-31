import { ArrowRight, Code2, Copy, ExternalLink, FilePen, FolderOpen, Hand, Lightbulb, Pencil, Pin, RotateCcw, SquareTerminal, StepForward, Trash2, Undo2, X } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { AgentActivity, Terminal, useEvents } from "../components/Activity";
import { Changes } from "../components/Diff";
import { Diagnostics } from "../components/Diagnostics";
import { Flow } from "../components/Flow";
import { Improvements } from "../components/Improvements";
import { Markdown } from "../components/Markdown";
import { ModelInput } from "../components/ModelInput";
import { AutoTextarea, Button, ConfirmButton, Empty, Failure, FieldForm, Labelled, StatusBadge, statusText, stepNoun, Switch, Tabs } from "../components/ui";
import { tip } from "../components/Tips";
import { type Attempt as AgentAttempt, type Change, compareID, type ContextManifest, del, filePath, get, improveID, post, put, type Run, type Settings, type StepDef, type StepState } from "../lib/api";
import { type Drafts, saved, saveThen, unsaved, without } from "../lib/drafts";
import { duration, money, plural, stripAnsi, tilde, tokens } from "../lib/format";
import { continuationChoice, enforces, harnessLabel, harnessNames, ladderModel, modelChoices, modelHelp, modelSummary, pastDecisions, structuredActivity, takeOverCommand } from "../lib/harness";
import { useClock, useDraft, useLoad, useStore, useTitle } from "../lib/store";

type View = "step" | "changes" | "files" | "improvements";

export function RunPage() {
  const { id } = useParams();
  const { listen } = useStore();
  const { data: run, error, reload } = useLoad(() => get<Run>(`/runs/${id}`), [id]);
  useTitle(run?.title ?? "Run");
  useEffect(() => {
    let timer = 0;
    const stop = listen((u) => {
      if (u === null || (u.run_id === id && u.run)) {
        clearTimeout(timer);
        timer = window.setTimeout(reload, 30);
      }
    });
    return () => {
      clearTimeout(timer);
      stop();
    };
  }, [id, listen, reload]);
  if (error && !run) return <Empty title="This run could not be opened">{error}</Empty>;
  if (!run || run.id !== id) return null;
  return <RunView key={run.id} run={run} />;
}

/** What the run has cost, child runs included, against the cap of its root run. */
function Spend({ id }: { id: string }) {
  const { runs, attempt } = useStore();
  const [draft, setDraft] = useState<string | null>(null);
  const summary = runs?.find((r) => r.id === id);
  if (!summary) return null;
  let root = summary;
  for (let up; (up = runs!.find((r) => r.id === root.parent_run_id)); ) root = up;
  const cap = root.budget_usd ?? 0;
  const save = async () => {
    if (await attempt(() => post(`/runs/${id}/budget`, { budget_usd: Number(draft) }), "Spending cap saved")) setDraft(null);
  };
  if (draft !== null) {
    return (
      <span className="spend">
        <input
          type="number"
          min={0}
          step="any"
          autoFocus
          aria-label="Spending cap ($)"
          placeholder="No cap"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") save();
            if (e.key === "Escape") setDraft(null);
          }}
        />
        <Button tip="Save the cap. Nothing restarts until you continue a step" onClick={save}>Save</Button>
        <Button kind="quiet" onClick={() => setDraft(null)}>Cancel</Button>
      </span>
    );
  }
  return (
    <span className="spend" {...tip("What this would cost at API prices. A Claude subscription is not charged per run")}>
      {cap > 0 ? `$${root.cost_usd.toFixed(2)} of $${cap.toFixed(2)}${root === summary ? "" : " for the whole run"}` : summary.cost_usd > 0 ? `${money(summary.cost_usd)} at API prices` : null}
      <Button kind="quiet" icon={Pencil} aria-label="Change the spending cap" tip="Change the spending cap" onClick={() => setDraft(String(cap || ""))} />
    </span>
  );
}

/** The step that deserves attention: one that needs a person, then one that is working, then the last to finish. */
function focusOf(run: Run): string {
  const steps = run.workflow.steps;
  for (const s of ["waiting", "failed", "running"] as const) {
    const hit = steps.find((d) => run.steps[d.id].status === s);
    if (hit) return hit.id;
  }
  // A finished run is best summed up by its last agent.
  const last = (agent: boolean) => steps.findLast((d) => run.steps[d.id].attempts.length > 0 && (!agent || d.type === "agent"))?.id;
  return (run.status === "succeeded" && last(true)) || (last(false) ?? steps[0].id);
}

function RunView({ run }: { run: Run }) {
  const { attempt } = useStore();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const picked = params.get("step");
  const focus = focusOf(run);
  const selected = picked && run.steps[picked] ? picked : focus;
  const now = useClock(run.status === "running");
  const improving = run.workflow_id === improveID;
  const comparing = run.workflow_id === compareID;
  const live = run.status === "running" || run.status === "waiting";
  const improvable = !!run.review || (!live && run.requests > 0 && !improving && !comparing);
  const asked = (params.get("view") as View) ?? "step";
  const view = asked === "improvements" && !improvable ? "step" : asked;
  const undecided = run.review?.suggestions.filter((s) => !s.state).length ?? 0;
  const go = (p: Record<string, string>) => setParams(p, { replace: true });

  // Kept here so that edits outlive the document's tab, its step and a new attempt.
  const [drafts, setDrafts] = useState<Drafts>({});
  const [saves, setSaves] = useState(0);
  const editing = Object.keys(drafts).length > 0;
  const editor: Editor = {
    drafts,
    saves,
    edit: (path, draft) => {
      // Editing also pins the step.
      if (draft && !picked && view === "step") go({ step: selected });
      setDrafts((all) => (draft ? { ...all, [path]: draft } : without(all, path)));
    },
    save: async (path, text) => {
      await put(`/runs/${run.id}/file`, { path, content: text });
      setDrafts((all) => saved(all, path, text));
      setSaves((n) => n + 1);
    },
  };

  // Choosing a step pins it, until the run moves on to something new. An open editor stays in view.
  const lastFocus = useRef(focus);
  useEffect(() => {
    if (lastFocus.current !== focus) {
      lastFocus.current = focus;
      if (picked && !editing) setParams({}, { replace: true });
    }
  }, [focus, picked, editing, setParams]);

  const def = run.workflow.steps.find((s) => s.id === selected)!;
  const state = run.steps[selected];
  const waitingElsewhere = run.workflow.steps.find((s) => run.steps[s.id].status === "waiting" && s.id !== selected);
  const open = (target: string) => attempt(() => post(`/runs/${run.id}/open`, { target }));

  const note = (id: string) => {
    const s = run.steps[id];
    const d = run.workflow.steps.find((x) => x.id === id)!;
    const a = s.attempts.at(-1);
    if (d.type === "foreach" && s.children?.length) {
      const done = s.children.filter((c) => c.status === "succeeded").length;
      const waiting = s.children.filter((c) => c.status === "waiting").length;
      if (waiting > 0) return `${waiting} waiting · ${done}/${s.children.length}`;
      if (s.status === "running" || s.status === "succeeded") return `${done}/${s.children.length} done`;
    }
    if (s.status === "running" && a) return `${duration(a.started_at, undefined, now)}${s.attempts.length > 1 ? ` · attempt ${s.attempts.length}` : ""}`;
    if (s.status === "waiting") return s.question ? "Has a question" : "Your turn";
    if (s.status === "failed" || s.status === "skipped" || s.status === "cancelled") return statusText(s.status);
    if (s.status === "succeeded" && a?.finished_at && d.type !== "handoff") return duration(a.started_at, a.finished_at);
    if (s.status === "succeeded") return "Approved";
    return stepNoun[d.type];
  };

  return (
    <div className="run">
      <header className="run-head">
        <div className="run-title">
          <h1 title={run.title}>{run.title}</h1>
          <p>
            <StatusBadge status={run.status} />
            {run.yolo && <span {...tip("An agent makes handoff decisions and answers questions without a person")}>Yolo mode</span>}
            <Link to={improving ? "/improve" : comparing ? `/compare/${run.group}` : `/workflows/${run.workflow_id}`}> {run.workflow.name}</Link>
            {run.parent_run_id && <Link to={`/runs/${run.parent_run_id}`}>From parent run</Link>}
            <span>{duration(run.created_at, run.finished_at, now)}</span>
            <Spend id={run.id} />
            {run.workflow.defaults.harness && <span {...tip("The harness for steps that do not name their own")}>{harnessLabel(run.workflow.defaults.harness)}</span>}
            {run.workspace.branch && <code>{run.workspace.branch}</code>}
          </p>
        </div>
        <div className="actions">
          <Button
            kind="quiet"
            icon={Pin}
            className={`run-pin ${run.pinned ? "pinned" : ""}`}
            aria-label={run.pinned ? "Unpin run" : "Pin run"}
            aria-pressed={!!run.pinned}
            tip={run.pinned ? "Unpin this run so it follows the normal history limit" : "Pin this run so it stays in the runs list"}
            onClick={() => attempt(() => post(`/runs/${run.id}/pin`, { pinned: !run.pinned }))}
          />
          <Button kind="quiet" icon={FolderOpen} tip={`Show the files this run works on in Finder: ${tilde(run.workspace.path)}`} aria-label="Open folder" onClick={() => open("folder")} />
          <Button kind="quiet" icon={SquareTerminal} tip="Open a terminal in this run's folder, to look around or run commands yourself. Choose which terminal in Settings" aria-label="Open in terminal" onClick={() => open("terminal")} />
          <Button kind="quiet" icon={Code2} tip="Open this run's folder in your editor. Choose which editor in Settings" aria-label="Open in editor" onClick={() => open("editor")} />
          {live ? (
            <>
              {!run.yolo && <ConfirmButton icon={Hand} tip="An agent will make decisions and answer questions, including in child runs; this may have consequential effects and extra cost" confirm="Let an agent decide without you?" onClick={() => attempt(() => post(`/runs/${run.id}/yolo`))}>Enable yolo</ConfirmButton>}
              <ConfirmButton icon={X} tip="Stop the steps that are running. Files stay as they are" confirm="Stop this run?" onClick={() => attempt(() => post(`/runs/${run.id}/cancel`))}>
                Cancel
              </ConfirmButton>
            </>
          ) : (
            <>
              <ConfirmButton
                kind="quiet"
                icon={Trash2}
                confirm={run.workspace.type === "new" ? "Delete? The project is kept" : run.workspace.repo ? "Delete? Uncommitted changes are lost" : "Delete this run?"}
                aria-label="Delete run"
                tip={`Delete this run and its history. ${run.workspace.type === "scratch" ? "Its files are deleted too" : run.workspace.repo ? "Its worktree goes too, with any uncommitted changes. Its branch is kept only if it has commits found nowhere else" : "The project folder is kept"}`}
                onClick={async () => {
                  if (await attempt(() => del(`/runs/${run.id}`), "Run deleted")) navigate("/");
                }}
              />
              <Button icon={RotateCcw} tip="Start a new run with the same answers, which you can change first" onClick={() => (improving ? navigate("/improve", { state: { request: run.inputs.request, agent: run.launch_agent } }) : comparing ? navigate("/compare", { state: { task: run.inputs.task, check: run.inputs.check, repo: run.workspace.repo } }) : navigate(`/start/${run.workflow_id}?from=${run.id}`))}>
                Run again
              </Button>
            </>
          )}
        </div>
      </header>

      <div className="run-body">
        <aside className="rail">
          <Flow steps={run.workflow.steps} selected={view === "step" ? selected : null} onSelect={(id) => go({ step: id })} status={(id) => run.steps[id].status} note={note} />
          <Inputs run={run} />
        </aside>
        <section className="stage">
          <Tabs<View>
            label="Run views"
            value={view}
            onChange={(v) => go(v === "step" ? { step: selected } : { view: v, step: selected })}
            tabs={[
              ["step", def.name, "The selected step: what it did and what you can do next"],
              ["changes", "Changes", "Every file that differs from when the run started"],
              ["files", "Files", "Browse and edit the files in the workspace"],
              ...(improvable ? [["improvements", undecided ? `Improvements (${undecided})` : "Improvements", "Lasting edits to the workflow and its context files, from the changes you asked for"] as [View, string, string]] : []),
            ]}
          />
          {waitingElsewhere && (
            <button className="turn-bar" onClick={() => go({ step: waitingElsewhere.id })}>
              <Hand size={15} /> Your turn: {waitingElsewhere.name} <ArrowRight size={15} />
            </button>
          )}
          {undecided > 0 && !waitingElsewhere && view !== "improvements" && (
            <button className="improve-bar" onClick={() => go({ view: "improvements", step: selected })}>
              <Lightbulb size={15} /> {plural(undecided, "suggestion")} to improve this workflow <ArrowRight size={15} />
            </button>
          )}
          {view === "improvements" ? (
            <div className="scroll pad">
              <Improvements run={run} />
            </div>
          ) : view === "changes" ? (
            <div className="scroll pad">
              <ChangesView run={run} />
            </div>
          ) : view === "files" ? (
            <FilesView run={run} editor={editor} />
          ) : def.type === "handoff" ? (
            <HandoffView key={def.id} run={run} def={def} state={state} editor={editor} />
          ) : def.type === "foreach" ? (
            <ForeachView key={def.id} run={run} def={def} state={state} now={now} />
          ) : (
            <WorkView key={def.id} run={run} def={def} state={state} now={now} />
          )}
        </section>
      </div>
    </div>
  );
}

function Inputs({ run }: { run: Run }) {
  const shown = (run.workflow.inputs ?? []).filter((f) => run.inputs[f.id]);
  if (!shown.length) return null;
  return (
    <details className="inputs">
      <summary>Inputs</summary>
      <dl>
        {shown.map((f) => (
          <div key={f.id}>
            <dt>{f.label}</dt>
            <dd>{run.inputs[f.id]}</dd>
          </div>
        ))}
      </dl>
    </details>
  );
}

function ForeachView({ run, def, state, now }: { run: Run; def: StepDef; state: StepState; now: number }) {
  const attempt = state.attempts.at(-1);
  const children = state.children ?? [];
  const done = children.filter((c) => c.status === "succeeded").length;
  const failed = children.filter((c) => c.status === "failed").length;
  const waiting = children.filter((c) => c.status === "waiting").length;

  if (!attempt) {
    return (
      <div className="scroll pad">
        <Empty title={state.status === "skipped" ? "This step was skipped" : state.status === "cancelled" ? "Cancelled before it started" : "This step has not started"}>
          {state.status === "skipped" ? (
            <p>
              Its condition was not met: <code>{def.when}</code>
            </p>
          ) : (
            state.status === "pending" && (
              <p>
                When ready, it runs <code>{def.workflow}</code> for each item in the list.
              </p>
            )
          )}
        </Empty>
      </div>
    );
  }

  return (
    <div className="work">
      <div className="work-head">
        <StatusBadge status={state.status} />
        <span className="muted">
          <code>{def.workflow}</code>
          {children.length > 0 && ` · ${done}/${children.length} done`}
          {waiting > 0 && ` · ${waiting} waiting`}
          {failed > 0 && ` · ${failed} failed`}
          {def.parallel ? " · parallel" : " · sequential"}
          {` · ${duration(attempt.started_at, attempt.finished_at, now)}`}
        </span>
      </div>
      <div className="scroll pad">
        {children.length === 0 ? (
          <Empty title={state.status === "running" ? "Starting…" : "No items to run"}>
            {state.output && <p>{state.output}</p>}
          </Empty>
        ) : (
          <ul className="foreach-list">
            {children.map((c) => (
              <li key={c.index} className={`foreach-item ${c.status}`}>
                <div className="foreach-item-main">
                  <StatusBadge status={c.status} />
                  <span className="foreach-item-text">{c.title || c.item}</span>
                  {c.run_id && (
                    <Link className="foreach-link" to={`/runs/${c.run_id}`}>
                      Open run <ExternalLink size={13} />
                    </Link>
                  )}
                </div>
                {c.title && c.title !== c.item && <div className="muted foreach-sub">{c.item}</div>}
                {c.error && <Failure>{c.error}</Failure>}
              </li>
            ))}
          </ul>
        )}
      </div>
      <StepActions run={run} def={def} state={state} />
    </div>
  );
}

/** Agent and command steps. */
function WorkView({ run, def, state, now }: { run: Run; def: StepDef; state: StepState; now: number }) {
  const count = state.attempts.length;
  const [pinned, setPinned] = useState<number | null>(null);
  const index = pinned !== null && pinned < count ? pinned : count - 1;
  const attempt = state.attempts[index];
  const latest = index === count - 1;
  const running = attempt?.status === "running";
  const [tab, setTab] = useState<"result" | "activity" | "context" | "prompt" | null>(null);
  useEffect(() => setPinned(null), [count]);

  if (!attempt) {
    return (
      <div className="scroll pad">
        <Empty title={state.status === "skipped" ? "This step was skipped" : state.status === "cancelled" ? "Cancelled before it started" : "This step has not started"}>
          {state.status === "skipped" ? (
            <p>
              Its condition was not met: <code>{def.when}</code>
            </p>
          ) : (
            state.status === "pending" && <p>It starts when the steps before it are done.</p>
          )}
        </Empty>
        <h3 className="section">{def.type === "shell" ? "Command" : "Prompt"}</h3>
        <pre className="source-text">{def.run ?? def.prompt}</pre>
      </div>
    );
  }

  const agent = def.type === "agent";
  const used = tokens(attempt);
  const shown = tab && (tab !== "context" || attempt.context) ? tab : (running || !agent || !attempt.output ? "activity" : "result");
  const models = modelSummary(attempt);
  return (
    <div className="work">
      <div className="work-head">
        <StatusBadge status={attempt.status} />
        <span className="muted" {...tip(agent && models.all ? `Models used: ${models.all}` : undefined)}>
          {duration(attempt.started_at, attempt.finished_at, now)}
          {agent && ` · ${attempt.harness ? harnessLabel(attempt.harness) : "legacy harness"}${attempt.harness ? ` · ${models.text}` : ""}`}
          {attempt.rungs ? ` · rung ${attempt.rung} of ${attempt.rungs}` : ""}
          {attempt.turns ? ` · ${plural(attempt.turns, "turn")}` : ""}
          {used && (
            <>
              {" · "}
              <span {...tip(used.help)}>{used.total}</span>
            </>
          )}
          {attempt.cost_usd ? ` · ${money(attempt.cost_usd)}` : ""}
        </span>
        {count > 1 && (
          <select aria-label="Attempt" {...tip("This step ran more than once. Choose which attempt to look at")} value={index} onChange={(e) => setPinned(Number(e.target.value))}>
            {state.attempts.map((a, i) => (
              <option key={i} value={i}>
                Attempt {i + 1}: {{ start: "first go", feedback: "your feedback", answer: "your answer", check: "fixing a failed check", resume: "continued", escalate: "moved up the ladder" }[a.reason] ?? a.reason}
              </option>
            ))}
          </select>
        )}
        <span className="spacer" />
        <Tabs
          label="Step details"
          value={shown}
          onChange={setTab}
          tabs={[...(agent && attempt.output ? [["result", "Result", "The agent's final message, which is passed to the next step"] as ["result", string, string]] : []), ["activity", agent ? "Activity" : "Output", agent ? "What the agent said and did, as it happens" : "What the command printed"], ...(attempt.context ? [["context", "Context", "What went into the prompt, and the files the agent read"] as ["context", string, string]] : []), ["prompt", agent ? "Prompt" : "Command", agent ? "Exactly what the agent was asked, with earlier work filled in" : "The command that was run"]]}
        />
      </div>

      {shown === "result" && (
        <div className="scroll pad">
          <Markdown>{attempt.output!}</Markdown>
          {attempt.denials && <Denials list={attempt.denials} />}
        </div>
      )}
      {shown === "activity" && <Log key={index} run={run} def={def} index={index} running={running} started={attempt.started_at} now={now} session={!!attempt.session_id} harness={attempt.harness} />}
      {shown === "context" && attempt.context && <ContextPanel context={attempt.context} />}
      {shown === "prompt" && (
        <div className="scroll pad">
          <pre className="source-text">{attempt.prompt}</pre>
        </div>
      )}

      {latest && <StepActions run={run} def={def} state={state} attempt={attempt} />}
    </div>
  );
}

function ContextPanel({ context: c }: { context: ContextManifest }) {
  const n = (v: number) => v.toLocaleString("en");
  const files = (title: string, list: string[] = [], note = "", bad = false) =>
    list.length > 0 && (
      <>
        <h3 className="section">{title}</h3>
        {note && <p className={bad ? "minus" : "muted"}>{note}</p>}
        <ul className="context-files">
          {list.map((f) => (
            <li key={f}>
              <code>{f}</code>
            </li>
          ))}
        </ul>
      </>
    );
  const allowed = c.actual_read?.filter((f) => !c.out_of_scope?.includes(f) && !c.forbidden_hit?.includes(f)) ?? [];
  return (
    <div className="scroll pad">
      <p>
        The prompt and instructions came to about <strong>{n(c.total_tokens)} tokens</strong> ({n(c.total_bytes)} bytes). Tokens are estimated at four bytes each. A resumed conversation also holds its earlier messages, which are not counted here.
      </p>
      {!!c.budget_tokens && (
        <div className={`context-budget${c.over_budget ? " over" : ""}`}>
          <progress aria-label="Context budget used" max={c.budget_tokens} value={Math.min(c.counted_tokens, c.budget_tokens)} />
          <span>
            {n(c.counted_tokens)} of {n(c.budget_tokens)} budgeted tokens{c.over_budget && ", over budget"}
          </span>
        </div>
      )}
      <div className="table-scroll">
        <table className="scores">
          <thead>
            <tr>
              <th>Part</th>
              <th>Kind</th>
              <th>Bytes</th>
              <th>Est. tokens</th>
            </tr>
          </thead>
          <tbody>
            {c.sources.map((s, i) => (
              <tr key={i}>
                <td>{s.label}</td>
                <td>
                  {s.kind}
                  {!!c.budget_tokens && s.kind === "follow-up" && <span className="muted"> (not budgeted)</span>}
                </td>
                <td>{n(s.bytes)}</td>
                <td>{n(s.tokens)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {files("Read despite being told not to", c.forbidden_hit, "These match the step's do_not_load list.", true)}
      {files("Read beyond what the step lists", c.out_of_scope?.filter((f) => !c.forbidden_hit?.includes(f)), "The step does not name these files. That can be fine, or a sign its inputs are incomplete.")}
      {files("Files read", allowed)}
      {files("Files the step names", c.declared_read)}
      {files("Told not to read", c.do_not_load)}
      {c.actual_read && <p className="muted">Only files opened with the agent's read tool are listed, not those it searched or opened with a command.</p>}
    </div>
  );
}

function Denials({ list }: { list: string[] }) {
  return (
    <details className="denials">
      <summary>{plural(list.length, "action was", "actions were")} blocked by permissions</summary>
      <ul>
        {list.map((d, i) => (
          <li key={i}>
            <code>{d}</code>
          </li>
        ))}
      </ul>
    </details>
  );
}

function Log({ run, def, index, running, started, now, session, harness }: { run: Run; def: StepDef; index: number; running: boolean; started: string; now: number; session: boolean; harness?: string }) {
  const events = useEvents(run.id, def.id, index);
  if (!events) return <div className="scroll" />;
  const lines = def.type === "shell" || !structuredActivity(harness, session, events);
  return <>
    {running && <Diagnostics run={run.id} step={def.id} attempt={index} started={started} events={events} now={now} />}
    {lines ? <Terminal events={events} running={running} /> : <AgentActivity events={events} running={running} />}
  </>;
}

function StepActions({ run, def, state, attempt: current }: { run: Run; def: StepDef; state: StepState; attempt?: AgentAttempt }) {
  const { attempt, toast } = useStore();
  const [text, setText] = useDraft(`${run.id}/${def.id}`);
  const [open, setOpen] = useState(false);
  const initial = continuationChoice(current, state, run, def);
  const [harness, setHarness] = useState(initial.harness);
  const [model, setModel] = useState(initial.model);
  const [all, setAll] = useState(false);
  const settings = useLoad(() => get<Settings>("/settings"), []);
  const act = (action: string, body: object = {}) => async () => {
    if (await attempt(() => post(`/runs/${run.id}/steps/${def.id}/${action}`, body))) {
      setText("");
      setOpen(false);
    }
  };
  const agent = def.type === "agent";
  const each = def.type === "foreach";
  const showForm = () => {
    setHarness(initial.harness);
    setModel(initial.model);
    setAll(false);
    setOpen(true);
  };

  if (state.status === "running") return null;
  if (state.status === "waiting" && state.question) {
    return (
      <div className="decision turn">
        <h3>
          <Hand size={16} /> The agent needs an answer
        </h3>
        <Markdown>{state.question}</Markdown>
        <AutoTextarea autoFocus rows={2} value={text} onChange={(e) => setText(e.target.value)} placeholder="Your answer" aria-label="Your answer" onKeyDown={onSubmit(() => text.trim() && act("answer", { text })())} />
        <footer>
          <span className="muted">The agent carries on from where it stopped.</span>
          <span className="spacer" />
          <Button kind="turn" tip="⌘ Enter" disabled={!text.trim()} onClick={act("answer", { text })}>
            Send answer
          </Button>
        </footer>
      </div>
    );
  }

  const failed = state.status === "failed";
  const stopped = failed || state.status === "cancelled";
  const config = settings.data?.config;
  const plugins = settings.data?.plugins;
  const selectedHarness = harness || config?.default_harness || "claude";
  const historicalHarness = current?.harness ?? state.agent_override?.harness ?? run.agent_override?.harness ?? run.launch_agent?.harness;
  const changedHarness = !!current?.harness && selectedHarness !== current.harness;
  const unavailable = model !== ladderModel && settings.data?.found[selectedHarness] === false;
  const session = current?.session_id;
  const command = session ? takeOverCommand(current?.harness, session, plugins) : undefined;
  const takeOver = command && (
    <>
      <Button
        kind="quiet"
        icon={SquareTerminal}
        tip="Open this conversation in your terminal, and carry on with the agent yourself"
        onClick={() => attempt(() => post(`/runs/${run.id}/open`, { target: "terminal", step: def.id, attempt: state.attempts.length - 1 }))}
      >
        Take over in terminal
      </Button>
      <Button
        kind="quiet"
        icon={Copy}
        aria-label="Copy session command"
        tip="Copy the command that opens this conversation, to paste in any terminal"
        onClick={() => navigator.clipboard.writeText(`cd '${run.workspace.path.replaceAll("'", "'\\''")}' && ${command}`).then(() => toast("Copied. Paste it in a terminal to take over."))}
      />
    </>
  );
  return (
    <div className={`decision ${failed ? "bad" : ""}`}>
      {failed && <Failure>{state.error}</Failure>}
      {open && agent && (
        <AutoTextarea
          autoFocus
          rows={2}
          value={text}
          onChange={(e) => setText(e.target.value)}
          aria-label="Instructions for the agent"
          placeholder={stopped ? "Anything the agent should know? (optional)" : "What should be different?"}
        />
      )}
      {open && agent && stopped && (
        <div className="continuation-options">
          <div className="decision-fields">
            <Labelled label="Harness" help="The choice is kept for later attempts of this step.">
              <select aria-label="Continuation harness" value={selectedHarness} onChange={(e) => { setHarness(e.target.value); setModel(""); }}>
                {harnessNames(config ?? {}, historicalHarness, plugins).map((name) => (
                  <option key={name} value={name} disabled={settings.data?.found[name] === false && name !== historicalHarness}>
                    {harnessLabel(name, plugins)}{settings.data?.found[name] === false ? " (not installed)" : ""}
                  </option>
                ))}
              </select>
            </Labelled>
            <Labelled label="Model" help={config ? modelHelp(config, selectedHarness, undefined, plugins) : "Leave blank to use the harness default."}>
              <ModelInput choices={modelChoices(config ?? {}, selectedHarness, plugins)} aria-label="Continuation model" value={model} onChange={(e) => setModel(e.target.value)} placeholder="Harness default" />
            </Labelled>
          </div>
          <Switch checked={all} onChange={setAll} tip="Applies only to attempts started after this one. It does not edit the workflow or change attempts already running">
            Use for future agent attempts throughout this run
          </Switch>
          {all && <p className="help">This includes steps with explicit workflow settings. Running attempts and the source workflow stay unchanged.</p>}
          {changedHarness && (
            <p className="continuation-warning">
              Conversation memory is not transferred: the new harness receives the task and recent recorded output as history. Permission enforcement may change{(def.permissions ?? run.workflow.defaults.permissions) === "read" && !enforces(config ?? {}, selectedHarness, "read", plugins) ? "; in particular, this read-only step may be able to write" : ""}. Inspect the new harness's rules before continuing.
            </p>
          )}
        </div>
      )}
      <footer>
        {takeOver}
        <span className="spacer" />
        {open && agent ? (
          <>
            <Button onClick={() => setOpen(false)}>Back</Button>
            <Button
              kind="primary"
              icon={StepForward}
              tip={changedHarness ? "Continue with bounded history instead of the old conversation. Later steps run again" : "The agent keeps its session when the harness owns one. Later steps run again"}
              disabled={(!stopped && !text.trim()) || unavailable}
              onClick={act("rerun", stopped ? { keep: true, text, harness: selectedHarness, model, all } : { keep: true, text })}
            >
              {stopped ? "Continue" : "Continue session"}
            </Button>
          </>
        ) : (
          <>
            {failed && (
              <ConfirmButton tip="Ignore the failure and carry on with the next step" confirm="Treat as done and move on?" onClick={act("accept")}>
                Accept as it is
              </ConfirmButton>
            )}
            <ConfirmButton icon={RotateCcw} tip={agent ? "Run this step from the beginning, with no memory of this attempt. Files stay as they are" : each ? "Start a new run for every item, including those that succeeded" : "Run this command again"} confirm="Later steps will run again" onClick={act("rerun", { keep: false })}>
              {agent ? "Start again" : "Run again"}
            </ConfirmButton>
            {each && stopped && (
              <Button kind="primary" icon={StepForward} tip="Keep the runs that succeeded or are still active, and start the others again" onClick={act("rerun", { keep: true })}>
                Continue
              </Button>
            )}
            {agent && (
              <Button kind={stopped ? "primary" : undefined} icon={StepForward} tip={stopped ? "Pick up where the agent stopped, optionally with another harness or model" : "Tell the agent what to do differently. It remembers what it did"} onClick={showForm}>
                {stopped ? "Continue" : "Ask for changes"}
              </Button>
            )}
          </>
        )}
      </footer>
    </div>
  );
}

const onSubmit = (fn: () => unknown) => (e: React.KeyboardEvent) => {
  if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
    e.preventDefault();
    fn();
  }
};

/** The steps whose work a handoff presents, looking through handoffs and skipped steps. Worktree setup (setupStep in internal/engine/setup.go) is not work to review. */
function behind(run: Run, def: StepDef): StepDef[] {
  const out: StepDef[] = [];
  const seen = new Set<string>();
  const visit = (id: string) => {
    if (seen.has(id) || id === "_worktree_setup") return;
    seen.add(id);
    const d = run.workflow.steps.find((s) => s.id === id)!;
    if (d.type === "handoff" || run.steps[id].status === "skipped") d.needs.forEach(visit);
    else out.push(d);
  };
  def.needs.forEach(visit);
  return out;
}

function HandoffView({ run, def, state, editor }: { run: Run; def: StepDef; state: StepState; editor: Editor }) {
  const { attempt } = useStore();
  const [text, setText] = useDraft(`${run.id}/${def.id}`);
  const [fields, setFields] = useState<Record<string, string>>(state.fields ?? {});
  const before = useMemo(() => behind(run, def), [run, def]);
  const files = def.show ?? [...new Set(before.flatMap((s) => s.produces ?? []))];
  const waiting = state.status === "waiting";
  const version = run.steps[def.id].attempts.length;
  const changes = useLoad(() => get<Change[]>(`/runs/${run.id}/changes`), [run.id, version, run.status]);

  const edited = unsaved(editor.drafts);
  const [sending, setSending] = useState(false);

  const summaries = before.filter((s) => run.steps[s.id].output);
  const diff: [string, ReactNode, string?][] = changes.data?.length ? [["changes", `Changes (${changes.data.length})`, "Every file that differs from when the run started"]] : [];
  // A workflow that shows no files is asking about the changes themselves.
  const diffFirst = def.show?.length === 0;
  const tabs: [string, ReactNode, string?][] = [
    ...(diffFirst ? diff : []),
    ...files.map((f): [string, ReactNode, string] => [f, `${f.split("/").at(-1)}${edited.includes(f) ? " (unsaved)" : ""}`, f]),
    ...(summaries.length ? [["summary", "Summary", "What the steps before this one reported"] as [string, ReactNode, string]] : []),
    ...(diffFirst ? [] : diff),
  ];
  const [tab, setTab] = useState<string | null>(null);
  const shown = tab && tabs.some(([t]) => t === tab) ? tab : tabs[0]?.[0];

  if (state.status === "pending" || state.status === "cancelled" || state.status === "skipped") {
    return (
      <div className="scroll pad">
        <Empty title={state.status === "pending" ? "You will be asked here" : statusText(state.status)}>{state.status === "pending" && <p>The run stops at this handoff and waits for you.</p>}</Empty>
        {def.message && <Markdown>{fill(def.message, run)}</Markdown>}
      </div>
    );
  }

  const target = run.workflow.steps.find((s) => s.id === def.revise);
  const act = (action: "approve" | "revise") => async () => {
    if (sending) return;
    setSending(true);
    // An editor with nothing to save would hold the page on this step.
    for (const path of Object.keys(editor.drafts)) if (!edited.includes(path)) editor.edit(path, null);
    if (await attempt(() => saveThen(editor.drafts, editor.save, () => post(`/runs/${run.id}/steps/${def.id}/${action}`, { text, fields })))) setText("");
    setSending(false);
  };
  const past = pastDecisions(state.attempts);
  const deciding = modelSummary(state.attempts.at(-1) ?? {});
  const needed = (def.fields ?? []).find((f) => f.required && !(fields[f.id] ?? f.default ?? "").trim());

  return (
    <div className="work">
      <div className="scroll pad handoff">
        {state.status === "running" && <p className="muted" {...tip(deciding.all && `Models used: ${deciding.all}`)}>An agent is reviewing this handoff…{state.attempts.at(-1)?.models && ` ${deciding.text}`}</p>}
        {state.error && <Failure>{state.error}</Failure>}
        {def.message && (
          <div className={`ask ${waiting ? "turn" : ""}`}>
            <Markdown>{fill(def.message, run)}</Markdown>
          </div>
        )}
        {past.length > 0 && (
          <details className="past" open={!waiting}>
            <summary>{waiting ? `${plural(past.length, "round")} of feedback so far` : "Decision history"}</summary>
            {past.map((a, i) => (
              <blockquote key={i}>
                {a.message ?? a.error}
                <span className="muted" {...tip(modelSummary(a).all && `Models used: ${modelSummary(a).all}`)}>{a.reason === "yolo" ? `Agent decision${a.models ? ` · ${modelSummary(a).text}` : ""}` : a.reason === "revised" ? "Changes requested" : "Approved"}</span>
              </blockquote>
            ))}
          </details>
        )}
        {tabs.length > 1 && <Tabs label="What to look at" tabs={tabs} value={shown!} onChange={setTab} />}
        {shown === "summary" ? (
          summaries.map((s) => (
            <div key={s.id} className="summary">
              {summaries.length > 1 && <h3 className="section">{s.name}</h3>}
              {s.type === "shell" ? <pre className="source-text">{stripAnsi(run.steps[s.id].output!)}</pre> : <Markdown>{run.steps[s.id].output!}</Markdown>}
            </div>
          ))
        ) : shown === "changes" ? (
          <Changes changes={changes.data!} />
        ) : (
          shown && <Document key={shown + version} run={run.id} path={shown} editable={waiting} editor={editor} busy={sending} />
        )}
      </div>

      {waiting ? (
        <div className="decision turn">
          {def.fields && <div className="decision-fields"><FieldForm fields={def.fields} values={fields} onChange={(id, v) => setFields((o) => ({ ...o, [id]: v }))} /></div>}
          <AutoTextarea
            rows={2}
            value={text}
            onChange={(e) => setText(e.target.value)}
            aria-label="Your comments"
            placeholder={target ? "Comments. Needed to request changes, optional when approving" : "Comments for the next step (optional)"}
            onKeyDown={onSubmit(() => !needed && act("approve")())}
          />
          {edited.length > 0 && <p className="muted" role="status">Unsaved edits to {edited.join(", ")} will be saved first.</p>}
          <footer>
            <span className="muted">{target ? `Changes go back to “${target.name}”` : ""}</span>
            <span className="spacer" />
            {target && (
              <Button icon={Undo2} tip={text.trim() ? `Send your comments to “${target.name}”, then ask you again` : "Write what should change first"} disabled={sending || !text.trim()} onClick={act("revise")}>
                Request changes
              </Button>
            )}
            <Button kind="turn" icon={ArrowRight} disabled={sending || !!needed} tip={needed ? `Answer “${needed.label}” first` : "Accept the work and start the next step (⌘ Enter)"} onClick={act("approve")}>
              Approve and continue
            </Button>
          </footer>
        </div>
      ) : (
        <div className="decision">
          <footer>
            <StatusBadge status="succeeded">{state.decided_by === "agent" ? "Approved by agent" : "Approved"}</StatusBadge>
            {def.fields?.map((f) => state.fields?.[f.id] && (
              <span key={f.id} className="muted">
                {f.label} <strong>{f.type === "boolean" ? (state.fields[f.id] === "true" ? "Yes" : "No") : state.fields[f.id]}</strong>
              </span>
            ))}
            <span className="spacer" />
            <ConfirmButton icon={RotateCcw} tip="Reopen this handoff, to request changes or answer differently" confirm="Later steps will run again" onClick={() => attempt(() => post(`/runs/${run.id}/steps/${def.id}/rerun`, {}))}>
              Decide again
            </ConfirmButton>
          </footer>
        </div>
      )}
    </div>
  );
}

/** Fills in references in a handoff's message, as the engine does for prompts. */
function fill(text: string, run: Run): string {
  return text.replace(/\{\{\s*((?:inputs|steps)\.[A-Za-z0-9_.-]+|workspace)\s*\}\}/g, (_, ref: string) => {
    const [kind, a, b, c] = ref.split(".");
    if (kind === "workspace") return run.workspace.path;
    if (kind === "inputs") return run.inputs[a] ?? "";
    return (b === "output" ? run.steps[a]?.output : run.steps[a]?.fields?.[c]) ?? "";
  });
}

interface Editor {
  drafts: Drafts;
  /** Counts saves, so that an open document shows what was saved. */
  saves: number;
  /** Starts or changes a draft. Null discards it. */
  edit: (path: string, draft: Drafts[string] | null) => void;
  save: (path: string, text: string) => Promise<void>;
}

function Document({ run, path, editable, editor, busy }: { run: string; path: string; editable: boolean; editor: Editor; busy?: boolean }) {
  const { attempt } = useStore();
  const { data, error } = useLoad(() => get<{ content: string; binary?: boolean }>(filePath(run, path)), [run, path, editor.saves]);
  const draft = editor.drafts[path];
  if (error && !draft) return <Failure>{path} could not be read: {error}</Failure>;
  if (!data && !draft) return null;
  const markdown = /\.(md|markdown)$/i.test(path);
  return (
    <div className="document">
      <header>
        <code>{path}</code>
        <span className="spacer" />
        {draft ? (
          <>
            <Button tip="Close without keeping your edits" disabled={busy} onClick={() => editor.edit(path, null)}>Discard</Button>
            <Button kind="primary" tip="Write your edits to the file. Later steps see them" disabled={busy} onClick={() => attempt(() => editor.save(path, draft.text), "Saved")}>
              Save
            </Button>
          </>
        ) : (
          editable && !data!.binary && (
            <Button kind="quiet" icon={Pencil} tip="Change this file yourself" onClick={() => editor.edit(path, { from: data!.content, text: data!.content })}>
              Edit
            </Button>
          )
        )}
      </header>
      {draft ? (
        <textarea className="editor" autoFocus readOnly={busy} value={draft.text} onChange={(e) => editor.edit(path, { ...draft, text: e.target.value })} aria-label={`Edit ${path}`} spellCheck={markdown} />
      ) : data!.binary ? (
        <p className="muted pad">This file is not text.</p>
      ) : markdown ? (
        <div className="paper">
          <Markdown>{data!.content}</Markdown>
        </div>
      ) : (
        <pre className="source-text">{data!.content}</pre>
      )}
    </div>
  );
}

function ChangesView({ run }: { run: Run }) {
  const { data, error, reload } = useLoad(() => get<Change[]>(`/runs/${run.id}/changes`), [run]);
  if (error) return <Failure>{error}</Failure>;
  if (!data) return null;
  if (!data.length) return <Empty title="Nothing has changed yet">Files that this run adds, edits or deletes appear here.</Empty>;
  return (
    <>
      <header className="changes-head">
        <p>
          {plural(data.length, "file")} changed since the run started, <span className="plus">+{data.reduce((n, c) => n + c.added, 0)}</span> <span className="minus">−{data.reduce((n, c) => n + c.deleted, 0)}</span>
        </p>
        {run.status === "running" && (
          <Button kind="quiet" tip="Look again for files changed by the steps still running" onClick={reload}>
            Refresh
          </Button>
        )}
      </header>
      <Changes changes={data} />
    </>
  );
}

function FilesView({ run, editor }: { run: Run; editor: Editor }) {
  const { data, error } = useLoad(() => get<{ path: string; size: number }[]>(`/runs/${run.id}/files`), [run]);
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState<string | null>(null);
  if (error) return <Failure>{error}</Failure>;
  if (!data) return null;
  if (!data.length) return <Empty title="The workspace is empty">Files appear here as agents create them.</Empty>;
  const found = data.filter((f) => f.path.toLowerCase().includes(query.toLowerCase()));
  const edited = unsaved(editor.drafts);
  const path = open ?? data.find((f) => editor.drafts[f.path])?.path ?? data.find((f) => /^readme\.md$/i.test(f.path))?.path ?? data[0].path;
  return (
    <div className="files">
      <div className="file-list">
        <input type="search" placeholder="Find a file" aria-label="Find a file" value={query} onChange={(e) => setQuery(e.target.value)} />
        <ul>
          {found.slice(0, 500).map((f) => (
            <li key={f.path}>
              <button aria-pressed={f.path === path} onClick={() => setOpen(f.path)} title={f.path}>
                <FilePen size={13} /> {f.path}{edited.includes(f.path) && " (unsaved)"}
              </button>
            </li>
          ))}
          {found.length > 500 && <li className="muted pad">Search to see the other {found.length - 500}</li>}
        </ul>
      </div>
      <div className="scroll pad">
        <Document key={path} run={run.id} path={path} editable editor={editor} />
      </div>
    </div>
  );
}

