import { CornerDownRight, Play, Plus, Save, Sparkles, Trash2, X } from "lucide-react";
import { lazy, type ReactNode, Suspense, useEffect, useMemo, useRef, useState } from "react";
import { Link, useBlocker, useLocation, useNavigate, useParams } from "react-router-dom";
import { DraftAgentFields } from "../components/DraftAgentFields";
import { Flow } from "../components/Flow";
import { Markdown } from "../components/Markdown";
import { ModelInput } from "../components/ModelInput";
import { AutoTextarea, Button, ConfirmButton, Dialog, Failure, Labelled, PageFailure, stepIcon, stepNoun, Switch, Tabs } from "../components/ui";
import { tip } from "../components/Tips";
import { type AgentChoice, categories, categoryLabels, del, type Detail, type Entry, type Field, get, type Issue, post, put, type Settings, type SourceStatus, type StepDef, type StepType, type Workflow } from "../lib/api";
import * as doc from "../lib/doc";
import { plural, slug } from "../lib/format";
import { effortChoices, harnessLabel, harnessNames, modelChoices } from "../lib/harness";
import * as undoable from "../lib/history";
import { useAskDraft, useLoad, useStore, useTitle } from "../lib/store";

const YamlEditor = lazy(() => import("../components/YamlEditor"));

const starter = `name: New workflow
description: ""
workspace: scratch

steps:
  - id: agent
    name: First step
    type: agent
    prompt: |
      Describe what the agent should do.
`;

export function BuilderPage() {
  const { source, name } = useParams();
  const passed = useLocation().state as { yaml?: string } | null;
  const { data, error } = useLoad(async () => {
    const [detail, sources, settings] = await Promise.all([source ? get<Detail>(`/workflows/${source}/${name}`) : null, get<SourceStatus[]>("/sources"), get<Settings>("/settings")]);
    return { detail, sources, settings };
  }, [source, name]);
  if (error) return <PageFailure>{error}</PageFailure>;
  if (!data) return null;
  return <Builder key={data.detail?.id ?? "new"} initial={data.detail?.yaml ?? passed?.yaml ?? starter} fresh={!data.detail} source={source} name={name} sources={data.sources} settings={data.settings} />;
}

interface BuilderProps {
  initial: string;
  fresh: boolean;
  source?: string;
  name?: string;
  sources: SourceStatus[];
  settings: Settings;
}

type Panel = "step" | "workflow" | "yaml" | "guide";

function Builder({ initial, fresh, source, name, sources, settings }: BuilderProps) {
  const { attempt, toast } = useStore();
  const navigate = useNavigate();
  const [history, setHistory] = useState(() => undoable.start(initial));
  const { yaml } = history;
  const type = (next: string) => {
    const now = Date.now();
    setHistory((h) => undoable.type(h, next, now));
  };
  const change = (next: string) => setHistory((h) => undoable.change(h, next));
  const [saved, setSaved] = useState(fresh ? "" : initial);
  const [issues, setIssues] = useState<Issue[]>([]);
  const [picked, setPicked] = useState<string | null>(null);
  const [panel, setPanel] = useState<Panel>("workflow");
  const [insert, setInsert] = useState<{ after: string | null; x: number; y: number } | null>(null);
  const [dialog, setDialog] = useState<"save" | "ask" | null>(null);

  // While the YAML is broken, keep drawing the last version that could be read.
  const lastGood = useRef<Workflow | null>(null);
  const parsed = useMemo(() => doc.read(yaml), [yaml]);
  if (parsed) lastGood.current = parsed;
  const w = lastGood.current;
  const broken = !parsed;
  const selected = w?.steps.find((s) => s.id === picked) ?? null;
  const dirty = yaml !== saved && !(fresh && yaml === starter);
  useTitle(w?.name || "Workflow");

  useEffect(() => {
    let live = true;
    const t = setTimeout(() => {
      post<{ issues: Issue[] }>("/validate", { yaml }).then(
        (r) => live && setIssues(r.issues),
        () => {},
      );
    }, 250);
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [yaml]);

  // Set just before navigating away on purpose, as dirty is only updated on the next render.
  const settled = useRef(false);
  const leave = (to: string, replace = false) => {
    settled.current = true;
    navigate(to, { replace });
  };
  const leaving = useBlocker(({ currentLocation, nextLocation }) => dirty && !settled.current && currentLocation.pathname !== nextLocation.pathname);
  useEffect(() => {
    if (!dirty) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  const save = async () => {
    if (fresh) {
      setDialog("save");
      return false;
    }
    const ok = await attempt(() => put(`/workflows/${source}/${name}`, { yaml }), "Saved");
    if (ok) setSaved(yaml);
    return ok;
  };
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key === "s" && (e.metaKey || e.ctrlKey)) {
        e.preventDefault();
        if (dirty) save();
      }
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  });

  const add = (kind: StepType, beside = false) => {
    const r = beside && insert!.after ? doc.insertBeside(yaml, insert!.after, kind) : doc.insertAfter(yaml, insert!.after, kind);
    change(r.yaml);
    setPicked(r.id);
    setPanel("step");
    setInsert(null);
  };

  const bad = new Set(issues.map((i) => i.step).filter((s): s is string => !!s));
  const general = issues.filter((i) => !i.step);
  const pick = (id: string) => {
    setPicked(id);
    if (panel !== "step") setPanel("step");
  };

  return (
    <div className="builder">
      <header className="run-head">
        <div className="run-title">
          <h1>{w?.name || "Untitled workflow"}</h1>
          <p>
            <span>{fresh ? "Not saved yet" : `${source}/${name}.yaml`}</span>
            {dirty && !fresh && <span>Unsaved changes</span>}
            {issues.length > 0 ? <span className="minus">{plural(issues.length, "problem")}</span> : <span className="plus">Ready to run</span>}
          </p>
        </div>
        <div className="actions">
          {history.past.length > 0 && (
            <Button
              kind="quiet"
              tip="Take back your last change, or the last thing you typed"
              onClick={() => setHistory(undoable.undo)}
            >
              Undo
            </Button>
          )}
          {!fresh && (
            <ConfirmButton
              kind="quiet"
              icon={Trash2}
              confirm="Delete this workflow?"
              aria-label="Delete workflow"
              tip="Delete this workflow's file. Past runs are kept"
              onClick={async () => {
                if (await attempt(() => del(`/workflows/${source}/${name}`), "Workflow deleted")) {
                  leave("/workflows");
                }
              }}
            />
          )}
          <Button icon={Sparkles} tip="Describe a change, and have it made for you" onClick={() => setDialog("ask")}>
            Change with AI
          </Button>
          <Button icon={Save} disabled={!dirty} tip={dirty ? "Save to the source folder (⌘ S)" : "There is nothing to save"} onClick={save}>
            Save
          </Button>
          <Button
            kind="primary"
            icon={Play}
            disabled={issues.length > 0 || fresh}
            tip={fresh ? "Save it first" : issues.length ? "Fix the problems first" : dirty ? "Save, then start a run" : "Start a run"}
            onClick={async () => {
              if (!dirty || (await save())) leave(`/start/${source}/${name}`);
            }}
          >
            Run
          </Button>
        </div>
      </header>

      <div className="builder-body">
        <section className="canvas" onClick={(e) => e.target === e.currentTarget && setPanel("workflow")}>
          {broken && <Failure>The YAML cannot be read, so this picture is out of date. Fix it in the YAML tab.</Failure>}
          <div className={broken ? "stale" : ""}>
            <Flow steps={w?.steps ?? []} selected={panel === "step" ? picked : null} onSelect={pick} bad={bad} note={noteFor} onInsert={(after, at) => {
              if (broken) return;
              const r = at.getBoundingClientRect();
              setInsert({ after, x: r.left + r.width / 2, y: r.bottom + 6 });
            }} />
          </div>
        </section>
        <section className="stage">
          <Tabs<Panel>
            label="Builder panels"
            value={panel}
            onChange={setPanel}
            tabs={[
              ["workflow", "Workflow", "Name, inputs, where it works and defaults for every agent"],
              ["step", selected ? selected.name : "Step", "Settings for the selected step"],
              ["yaml", "YAML", "Edit the file itself. The picture and forms follow"],
              ["guide", "Guide", "Everything a workflow can contain"],
            ]}
          />
          {general.length > 0 && panel !== "guide" && <Failure>{general.map((i) => <div key={i.message}>{i.message}</div>)}</Failure>}
          {panel === "yaml" ? (
            <div className="yaml-panel">
              {issues.filter((i) => i.step).map((i) => (
                <p key={i.step + i.message} className="yaml-issue">
                  <strong>{i.step}</strong> {i.message}
                </p>
              ))}
              <Suspense fallback={null}>
                <YamlEditor value={yaml} onChange={type} />
              </Suspense>
            </div>
          ) : panel === "guide" ? (
            <Guide />
          ) : broken ? (
            <p className="muted pad">Fix the YAML to edit settings here.</p>
          ) : panel === "workflow" ? (
            <WorkflowForm yaml={yaml} w={w!} settings={settings} onType={type} onChange={change} />
          ) : selected ? (
            <StepForm
              key={selected.id}
              yaml={yaml}
              w={w!}
              step={selected}
              settings={settings}
              issues={issues.filter((i) => i.step === selected.id)}
              onType={type}
              onChange={change}
              onRename={(id) => {
                change(doc.rename(yaml, selected.id, id));
                setPicked(id);
              }}
              onRemove={() => {
                change(doc.remove(yaml, selected.id));
                setPicked(null);
                setPanel("workflow");
              }}
            />
          ) : (
            <p className="muted pad">Choose a step on the left, or use a + button to add one.</p>
          )}
        </section>
      </div>

      {insert && (
        <div className="menu-back" onClick={() => setInsert(null)} onKeyDown={(e) => e.key === "Escape" && setInsert(null)}>
          <div className="menu" role="menu" style={{ left: Math.max(150, insert.x), top: Math.min(insert.y, window.innerHeight - 290) }} onClick={(e) => e.stopPropagation()}>
            {(
              [
                ["agent", "An agent does a piece of work"],
                ["handoff", "The run stops for you"],
                ["shell", "Runs tests or a script"],
                ["foreach", "Runs a workflow for each item"],
              ] as [StepType, string][]
            ).map(([t, text], i) => {
              const Icon = stepIcon[t];
              return (
                <button key={t} role="menuitem" autoFocus={i === 0} onClick={() => add(t)}>
                  <Icon size={16} />
                  <span>
                    <strong>{stepNoun[t]}</strong>
                    {text}
                  </span>
                </button>
              );
            })}
            {insert.after && (
              <button role="menuitem" onClick={() => add("agent", true)}>
                <CornerDownRight size={16} />
                <span>
                  <strong>Parallel agent</strong>
                  Runs at the same time as “{w?.steps.find((s) => s.id === insert.after)?.name}”
                </span>
              </button>
            )}
          </div>
        </div>
      )}

      {dialog === "save" && (
        <SaveDialog
          sources={sources}
          suggested={slug(w?.name ?? "")}
          onClose={() => setDialog(null)}
          onSave={async (src, file) => {
            if (await attempt(() => put(`/workflows/${src}/${file}`, { yaml, create: true }), "Saved")) {
              leave(`/workflows/${src}/${file}`, true);
            }
          }}
        />
      )}
      {dialog === "ask" && (
        <AskDialog
          yaml={yaml}
          settings={settings}
          onClose={() => setDialog(null)}
          onDone={(next) => {
            change(next);
            setDialog(null);
            toast("Changed. Use Undo to go back.");
          }}
        />
      )}
      {leaving.state === "blocked" && (
        <Dialog title="Leave without saving?" onClose={() => leaving.reset()}>
          <p>Your changes to this workflow will be lost.</p>
          <footer>
            <Button kind="danger" onClick={() => leaving.proceed()}>
              Discard changes
            </Button>
            <Button kind="primary" onClick={() => leaving.reset()}>
              Keep editing
            </Button>
          </footer>
        </Dialog>
      )}
    </div>
  );

  function noteFor(id: string) {
    const s = w!.steps.find((x) => x.id === id)!;
    const parts = [stepNoun[s.type] ?? "Unknown type"];
    if (s.type === "agent" && (s.model || w!.defaults.model)) parts.push(s.model || w!.defaults.model!);
    if (s.type === "foreach" && s.workflow) parts.push(s.workflow);
    if (s.verdict) parts.push("judges");
    if (s.when) parts.push("conditional");
    return parts.join(" · ");
  }
}

function SaveDialog({ sources, suggested, onSave, onClose }: { sources: SourceStatus[]; suggested: string; onSave: (source: string, name: string) => Promise<void>; onClose: () => void }) {
  const [source, setSource] = useState(sources[0]?.name ?? "");
  const [name, setName] = useState(suggested);
  if (!sources.length) {
    return (
      <Dialog title="Save workflow" onClose={onClose}>
        <p>
          Workflows are saved to a source, and there are none yet. <Link to="/settings">Add one in Settings</Link>.
        </p>
      </Dialog>
    );
  }
  return (
    <Dialog title="Save workflow" onClose={onClose}>
      {sources.length > 1 && (
        <Labelled label="Source">
          <select value={source} onChange={(e) => setSource(e.target.value)}>
            {sources.map((s) => (
              <option key={s.name}>{s.name}</option>
            ))}
          </select>
        </Labelled>
      )}
      <Labelled label="File name" help={`workflows/${name || "…"}.yaml in ${source}`}>
        <input autoFocus value={name} onChange={(e) => setName(e.target.value.toLowerCase().replace(/[^a-z0-9_-]/g, "-"))} spellCheck={false} />
      </Labelled>
      <footer>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" disabled={!name} onClick={() => onSave(source, name)}>
          Save
        </Button>
      </footer>
    </Dialog>
  );
}

function AskDialog({ yaml, settings, onDone, onClose }: { yaml: string; settings: Settings; onDone: (yaml: string) => void; onClose: () => void }) {
  const { busy, ask } = useAskDraft();
  const [request, setRequest] = useState("");
  const [agent, setAgent] = useState<AgentChoice>({ harness: "" });
  return (
    <Dialog title="Change this workflow with AI" onClose={onClose} wide>
      <Labelled label="What should change?">
        <AutoTextarea autoFocus rows={4} value={request} disabled={busy} onChange={(e) => setRequest(e.target.value)} placeholder="Add a security review that runs alongside the code review, and stop for me if it finds anything serious." />
      </Labelled>
      <DraftAgentFields settings={settings} value={agent} onChange={setAgent} disabled={busy} />
      <footer>
        <span className="muted">You can undo the result.</span>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" icon={Sparkles} disabled={busy || !request.trim()} onClick={() => ask({ request, current: yaml, ...agent }, onDone)}>
          Make the change
        </Button>
      </footer>
    </Dialog>
  );
}

function Guide() {
  const { data } = useLoad(() => get<string>("/authoring"), []);
  return <div className="scroll pad">{data && <Markdown>{data}</Markdown>}</div>;
}

interface FormProps {
  yaml: string;
  w: Workflow;
  settings: Settings;
  /** For text fields, where a burst of typing is undone in one go. */
  onType: (yaml: string) => void;
  /** For everything else, undone one change at a time. */
  onChange: (yaml: string) => void;
}

function AgentOptions({ value, inherited, settings, type, choose }: { value: Partial<StepDef>; inherited?: Partial<StepDef>; settings: Settings; type: (key: string, v: unknown) => void; choose: (key: string, v: unknown) => void }) {
  const base = (v: string | undefined, otherwise: string) => `Default (${v || otherwise})`;
  const effectiveHarness = value.harness || inherited?.harness || settings.config.default_harness;
  const efforts = effortChoices(effectiveHarness, settings.plugins);
  return (
    <div className="grid">
      <Labelled label="Model" tip="haiku, sonnet, opus or a full model name. Pi uses the models you set for the first three in Settings, and can use an OpenRouter router. Other commands need {{model}} to use it">
        <ModelInput choices={modelChoices(settings.config, effectiveHarness, settings.plugins)} value={value.model ?? ""} placeholder={base(inherited?.model || settings.config.default_model, "your usual model")} onChange={(e) => type("model", e.target.value.trim())} />
      </Labelled>
      <Labelled label="Effort" tip="How hard the model thinks. Higher is slower and costs more. Supported harnesses come from plugin metadata">
        <select value={value.effort ?? ""} onChange={(e) => choose("effort", e.target.value)}>
          <option value="">{base(inherited?.effort, "normal")}</option>
          {(efforts.length ? efforts : value.effort ? [value.effort] : []).map((m) => (
            <option key={m}>{m}</option>
          ))}
        </select>
      </Labelled>
      <Labelled label="Permissions" tip="What the agent may do without asking. Nobody is there to ask, so anything else is blocked. Claude Code enforces this. Pi enforces only read, and other commands enforce nothing">
        <select value={value.permissions ?? ""} onChange={(e) => choose("permissions", e.target.value)}>
          <option value="">{base(inherited?.permissions, "auto")}</option>
          <option value="read">read: look, do not touch</option>
          <option value="edit">edit: change files</option>
          <option value="auto">auto: block risky actions</option>
          <option value="full">full: no checks</option>
        </select>
      </Labelled>
      <Labelled label="Harness" tip="The program that runs the agent. A harness named on a step is kept even if you choose another when you start a run">
        <select value={value.harness ?? ""} onChange={(e) => choose("harness", e.target.value)}>
          <option value="">{`Default (${harnessLabel(inherited?.harness || settings.config.default_harness, settings.plugins)})`}</option>
          {harnessNames(settings.config, undefined, settings.plugins).map((h) => (
            <option key={h} value={h}>
              {harnessLabel(h, settings.plugins)}
            </option>
          ))}
        </select>
      </Labelled>
      <Labelled label="Time limit (minutes)" tip="The step is stopped, and fails, if it takes longer">
        <input type="number" min={1} value={value.timeout_minutes ?? ""} placeholder={String(inherited?.timeout_minutes ?? 60)} onChange={(e) => type("timeout_minutes", e.target.value ? Number(e.target.value) : "")} />
      </Labelled>
      <Switch tip="Claude Code only. Roughly doubles the context each step starts with" checked={!!(value.integrations || inherited?.integrations)} onChange={(v) => choose("integrations", v || "")}>
        Load my MCP servers and skills
      </Switch>
    </div>
  );
}

function WorkflowForm({ yaml, w, settings, onType, onChange }: FormProps) {
  const type = (path: doc.Path, v: unknown) => onType(doc.set(yaml, path, v));
  const choose = (path: doc.Path, v: unknown) => onChange(doc.set(yaml, path, v));
  return (
    <div className="scroll pad form">
      <Labelled label="Name">
        <input value={w.name} onChange={(e) => onType(doc.setExact(yaml, ["name"], e.target.value))} />
      </Labelled>
      <Labelled label="Description" tip="Shown on the Workflows page">
        <AutoTextarea rows={2} value={w.description} onChange={(e) => onType(doc.setExact(yaml, ["description"], e.target.value))} />
      </Labelled>
      <Labelled label="Category" tip="Groups the workflow and its runs under a coloured heading">
        <select value={w.category ?? ""} onChange={(e) => choose(["category"], e.target.value)}>
          <option value="">Uncategorised</option>
          {categories.map((category) => (
            <option key={category} value={category}>
              {categoryLabels[category]}
            </option>
          ))}
        </select>
      </Labelled>
      <Labelled label="Where it works" tip="The folder the steps run in. A repo gets its own worktree and branch unless you say otherwise at the start">
        <select value={w.workspace} onChange={(e) => choose(["workspace"], e.target.value)}>
          <option value="new">A new project folder</option>
          <option value="repo">An existing repo</option>
          <option value="scratch">A private scratch folder</option>
        </select>
      </Labelled>
      <ListInput label="Tags" tip="For searching. Separate with commas" value={w.tags ?? []} onChange={(v) => type(["tags"], v)} />
      <h3 className="section">Inputs</h3>
      <p className="muted">Asked for when a run starts. Prompts use them as {"{{inputs.id}}"}.</p>
      <FieldsEditor yaml={yaml} path={["inputs"]} fields={w.inputs ?? []} onType={onType} onChange={onChange} noun="input" />
      <h3 className="section">Defaults for agent steps</h3>
      <AgentOptions value={w.defaults} settings={settings} type={(k, v) => type(["defaults", k], v)} choose={(k, v) => choose(["defaults", k], v)} />
    </div>
  );
}

function StepForm({ yaml, w, step, settings, issues, onType, onChange, onRename, onRemove }: FormProps & { step: StepDef; issues: Issue[]; onRename: (id: string) => void; onRemove: () => void }) {
  const index = w.steps.findIndex((s) => s.id === step.id);
  const type = (key: string | string[], v: unknown) => onType(doc.set(yaml, ["steps", index, ...[key].flat()], v));
  const choose = (key: string | string[], v: unknown) => onChange(doc.set(yaml, ["steps", index, ...[key].flat()], v));
  const before = doc.ancestors(w.steps, step.id);
  const earlierAgents = w.steps.filter((s) => before.has(s.id) && s.type === "agent");
  // Anything that does not already wait for this step can be waited for.
  const choices = w.steps.filter((s) => s.id !== step.id && !doc.ancestors(w.steps, s.id).has(step.id));
  const [id, setId] = useState(step.id);
  const idOk = /^[a-z][a-z0-9_-]*$/.test(id) && (id === step.id || !w.steps.some((s) => s.id === id));
  const refs = [...(w.inputs ?? []).map((f) => `inputs.${f.id}`), ...w.steps.filter((s) => before.has(s.id)).flatMap((s) => [...(s.type === "handoff" ? [] : [`steps.${s.id}.output`]), ...(s.fields ?? []).map((f) => `steps.${s.id}.fields.${f.id}`)])];
  const env = refs.map((r) => {
    const [kind, a, b, c] = r.toUpperCase().replaceAll("-", "_").split(".");
    return kind === "INPUTS" ? `"$INPUT_${a}"` : b === "OUTPUT" ? `"$STEP_${a}_OUTPUT"` : `"$STEP_${a}_FIELD_${c}"`;
  });

  const onFail = (
    <div className="grid">
      <Labelled label="If it fails" help="That step fixes it, then everything after it runs again.">
        <select value={step.on_fail?.retry ?? ""} onChange={(e) => (e.target.value ? choose(["on_fail", "retry"], e.target.value) : choose("on_fail", ""))}>
          <option value="">Stop and tell me</option>
          {earlierAgents.map((s) => (
            <option key={s.id} value={s.id}>
              Send back to {s.name}
            </option>
          ))}
        </select>
      </Labelled>
      {step.on_fail && (
        <Labelled label="At most this many times" tip="After this many fixes without passing, the run stops for you">
          <input type="number" min={1} value={step.on_fail.max ?? ""} placeholder="3" onChange={(e) => type(["on_fail", "max"], e.target.value ? Number(e.target.value) : "")} />
        </Labelled>
      )}
    </div>
  );

  return (
    <div className="scroll pad form">
      {issues.length > 0 && <Failure>{issues.map((i) => <div key={i.message}>{i.message}</div>)}</Failure>}
      <div className="grid">
        <Labelled label="Name">
          <input value={step.name} onChange={(e) => type("name", e.target.value)} />
        </Labelled>
        <Labelled label="Id" tip="How other steps refer to this one. Renaming it updates them" help={idOk ? undefined : "Use a unique id of lowercase letters, numbers, - and _"}>
          <input className="mono" value={id} spellCheck={false} aria-invalid={!idOk} onChange={(e) => setId(e.target.value)} onBlur={() => (idOk ? id !== step.id && onRename(id) : setId(step.id))} />
        </Labelled>
      </div>

      {step.type === "agent" && (
        <>
          <TemplateText label="Prompt" value={step.prompt ?? ""} refs={refs.map((r) => `{{${r}}}`)} onChange={(v) => type("prompt", v)} />
          <AgentOptions value={step} inherited={w.defaults} settings={settings} type={type} choose={choose} />
          <ListInput label="Files it must create" value={step.produces ?? []} onChange={(v) => type("produces", v)} placeholder="docs/plan.md" help="Separate with commas. The next handoff shows them." />
          {earlierAgents.length > 0 && (
            <Labelled label="Memory" tip="Continue an earlier step's conversation, so the agent knows everything it read and decided">
              <select value={step.session ?? ""} onChange={(e) => choose("session", e.target.value)}>
                <option value="">Start fresh, with the previous step's summary</option>
                {earlierAgents.map((s) => (
                  <option key={s.id} value={s.id}>
                    Remember everything from {s.name}
                  </option>
                ))}
              </select>
            </Labelled>
          )}
          <div className="labelled">
            <Switch
              tip="The agent must end with PASS or FAIL. A failure can send the work back to be fixed"
              checked={!!step.verdict}
              onChange={(v) => {
                const next = doc.set(yaml, ["steps", index, "verdict"], v);
                onChange(v ? next : doc.set(next, ["steps", index, "on_fail"], ""));
              }}
            >
              This step judges the work and can fail it
            </Switch>
          </div>
          {step.verdict && onFail}
        </>
      )}
      {step.type === "shell" && (
        <>
          <TemplateText label="Command" mono value={step.run ?? ""} refs={env} onChange={(v) => type("run", v)} help="Runs with bash. A non-zero exit is a failure." />
          <Labelled label="Time limit (minutes)" tip="The command is stopped, and fails, if it takes longer">
            <input type="number" min={1} value={step.timeout_minutes ?? ""} placeholder="60" onChange={(e) => type("timeout_minutes", e.target.value ? Number(e.target.value) : "")} />
          </Labelled>
          {onFail}
        </>
      )}
      {step.type === "handoff" && (
        <>
          <TemplateText label="What to ask" value={step.message ?? ""} refs={refs.map((r) => `{{${r}}}`)} onChange={(v) => type("message", v)} help="Markdown works here." />
          <Labelled label="“Request changes” goes to" tip="That agent gets your comments and tries again, then you are asked again">
            <select value={step.revise ?? ""} onChange={(e) => choose("revise", e.target.value)}>
              <option value="">Nobody: approve only</option>
              {earlierAgents.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          </Labelled>
          <ListInput label="Files to show" value={step.show ?? []} onChange={(v) => type("show", v)} placeholder="Files made by the steps before it" help="Separate with commas." />
          <h3 className="section">Form</h3>
          <p className="muted">Questions to answer when approving. Later prompts use them as {`{{steps.${step.id}.fields.id}}`}.</p>
          <FieldsEditor yaml={yaml} path={["steps", index, "fields"]} fields={step.fields ?? []} onType={onType} onChange={onChange} noun="question" />
        </>
      )}
      {step.type === "foreach" && <ForeachFields step={step} refs={refs} type={type} choose={choose} />}

      <h3 className="section">Order</h3>
      <div className="labelled">
        <span className="label">Runs after</span>
        <div className="chips">
          {choices.map((s) => (
            <label key={s.id} className="chip" {...tip(`Wait for “${s.name}” to finish first`)}>
              <input type="checkbox" checked={step.needs.includes(s.id)} onChange={(e) => onChange(doc.setNeeds(yaml, step.id, e.target.checked ? [...step.needs, s.id] : step.needs.filter((n) => n !== s.id)))} />
              {s.name}
            </label>
          ))}
          {choices.length === 0 && <span className="muted">Every other step comes after this one.</span>}
        </div>
        {step.needs.length === 0 && choices.length > 0 && <span className="help">Starts as soon as the run does.</span>}
      </div>
      <Labelled label="Only if" help="Leave empty to always run. For example: inputs.pr, or inputs.kind == api">
        <input className="mono" value={step.when ?? ""} spellCheck={false} onChange={(e) => type("when", e.target.value)} />
      </Labelled>
      <footer>
        <Button kind="quiet" icon={Trash2} tip="Remove this step. Undo brings it back" onClick={onRemove}>
          Remove step
        </Button>
      </footer>
    </div>
  );
}

/** Foreach step settings: target workflow, item list, title, parallel, and inputs. */
function ForeachFields({ step, refs, type, choose }: { step: StepDef; refs: string[]; type: (key: string | string[], v: unknown) => void; choose: (key: string | string[], v: unknown) => void }) {
  const entries = useLoad(() => get<Entry[]>("/workflows"), []).data ?? [];
  const chosen = entries.find((e) => e.id === step.workflow || e.id.endsWith(`/${step.workflow}`));
  const itemRefs = ["item", "index", ...refs].map((r) => `{{${r}}}`);
  const withMap = step.with ?? {};
  const inputKeys = [...new Set([...(chosen?.workflow?.inputs ?? []).map((f) => f.id), ...Object.keys(withMap)])];
  return (
    <>
      <Labelled label="Workflow to run" help="A workflow id such as source/name">
        <input list="workflow-ids" className="mono" value={step.workflow ?? ""} spellCheck={false} placeholder="source/name" onChange={(e) => type("workflow", e.target.value.trim())} />
        <datalist id="workflow-ids">
          {entries.map((e) => (
            <option key={e.id} value={e.id}>
              {e.workflow?.name ?? e.id}
            </option>
          ))}
        </datalist>
      </Labelled>
      <TemplateText label="Items" value={step.items ?? ""} refs={refs.map((r) => `{{${r}}}`)} onChange={(v) => type("items", v)} help="A JSON array, or one item per line (bullet markers are stripped)." />
      <TemplateText label="Run title (optional)" value={step.title ?? ""} refs={itemRefs} onChange={(v) => type("title", v)} help="Uses {{item}} and {{index}} for each triggered run." />
      <div className="labelled">
        <Switch checked={!!step.parallel} onChange={(v) => choose("parallel", v)} tip="Start all triggered runs at once instead of one after another">
          Run items in parallel
        </Switch>
      </div>
      {inputKeys.length > 0 && (
        <>
          <h3 className="section">Inputs passed to each run</h3>
          <p className="muted">Use {"{{item}}"} for the current item and {"{{index}}"} for its number.</p>
          {inputKeys.map((k) => {
            const field = chosen?.workflow?.inputs?.find((f) => f.id === k);
            return (
              <Labelled key={k} label={field?.label ?? k} help={field ? `id: ${k}` : undefined}>
                <input value={withMap[k] ?? ""} placeholder="{{item}}" onChange={(e) => type(["with", k], e.target.value)} />
              </Labelled>
            );
          })}
        </>
      )}
    </>
  );
}

/** A text area with buttons that insert references at the cursor. */
function TemplateText({ label, value, refs, onChange, mono, help }: { label: string; value: string; refs: string[]; onChange: (v: string) => void; mono?: boolean; help?: ReactNode }) {
  const ref = useRef<HTMLTextAreaElement>(null);
  const insert = (r: string) => {
    const t = ref.current!;
    t.focus();
    t.setRangeText(r, t.selectionStart, t.selectionEnd, "end");
    onChange(t.value);
  };
  return (
    <div>
      <Labelled label={label} help={help}>
        <textarea ref={ref} className={`auto prompt ${mono ? "mono" : ""}`} rows={mono ? 3 : 7} value={value} spellCheck={!mono} onChange={(e) => onChange(e.target.value)} />
      </Labelled>
      {refs.length > 0 && (
        <div className="refs">
          <span className="muted">Insert</span>
          {refs.map((r) => (
            <button key={r} type="button" {...tip("Insert this value where the cursor is")} onMouseDown={(e) => e.preventDefault()} onClick={() => insert(r)}>
              {r}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

/** Edits a list as comma-separated text, keeping what is typed until it loses focus. */
function ListInput({ label, value, onChange, placeholder, help, tip }: { label: string; value: string[]; onChange: (v: string[]) => void; placeholder?: string; help?: string; tip?: string }) {
  const [text, setText] = useState<string | null>(null);
  return (
    <Labelled label={label} help={help} tip={tip}>
      <input
        value={text ?? value.join(", ")}
        placeholder={placeholder}
        spellCheck={false}
        onChange={(e) => {
          setText(e.target.value);
          onChange(e.target.value.split(",").map((s) => s.trim()).filter(Boolean));
        }}
        onBlur={() => setText(null)}
      />
    </Labelled>
  );
}

function FieldsEditor({ yaml, path, fields, onType, onChange, noun }: { yaml: string; path: doc.Path; fields: Field[]; onType: (yaml: string) => void; onChange: (yaml: string) => void; noun: string }) {
  const type = (i: number, key: string, v: unknown) => onType(doc.set(yaml, [...path, i, key], v));
  const choose = (i: number, key: string, v: unknown) => onChange(doc.set(yaml, [...path, i, key], v));
  return (
    <div className="fields">
      {fields.map((f, i) => (
        <fieldset key={i}>
          <div className="grid">
            <Labelled label="Question">
              <input value={f.label ?? ""} placeholder={doc.humanise(f.id ?? "")} onChange={(e) => type(i, "label", e.target.value)} />
            </Labelled>
            <Labelled label="Id" tip="How prompts and commands refer to the answer">
              <input className="mono" value={f.id ?? ""} spellCheck={false} onChange={(e) => onType(doc.setExact(yaml, [...path, i, "id"], e.target.value))} />
            </Labelled>
            <Labelled label="Type" tip="How it is answered">
              <select value={f.type ?? "string"} onChange={(e) => choose(i, "type", e.target.value)}>
                <option value="string">One line</option>
                <option value="text">Several lines</option>
                <option value="select">Choose one</option>
                <option value="boolean">Yes or no</option>
                <option value="number">Number</option>
              </select>
            </Labelled>
            <Labelled label="Default" tip="Filled in already when the form opens">
              <input value={f.default ?? ""} onChange={(e) => type(i, "default", e.target.value)} />
            </Labelled>
          </div>
          {f.type === "select" && <ListInput label="Options" value={f.options ?? []} onChange={(v) => type(i, "options", v)} help="Separate with commas." />}
          <div className="field-foot">
            <Switch tip="It must be answered before going on" checked={!!f.required} onChange={(v) => choose(i, "required", v)}>
              Required
            </Switch>
            <Button kind="quiet" icon={X} onClick={() => onChange(doc.set(yaml, [...path, i], undefined))}>
              Remove
            </Button>
          </div>
        </fieldset>
      ))}
      <Button
        icon={Plus}
        onClick={() => {
          let id = noun;
          for (let n = 2; fields.some((f) => f.id === id); n++) id = `${noun}-${n}`;
          onChange(doc.setExact(yaml, [...path, fields.length], { id, label: `New ${noun}` }));
        }}
      >
        Add {noun === "input" ? "an input" : "a question"}
      </Button>
    </div>
  );
}
