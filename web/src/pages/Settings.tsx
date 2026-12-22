import { ArrowDown, ArrowUp, FolderGit2, Plus, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { ClaudeUsagePanel } from "../components/ClaudeUsage";
import { ModelInput } from "../components/ModelInput";
import { Button, ConfirmButton, Labelled, PageFailure, StatusBadge, Switch } from "../components/ui";
import { type Config, del, get, type HarnessPlugin, post, put, type Settings, type SourceStatus, type Telemetry } from "../lib/api";
import { plural, tilde } from "../lib/format";
import { builtInPi, harnessLabel, harnessNames, ladderModel, modelChoices, routers, suggestedLadder } from "../lib/harness";
import { useLoad, useStore, useTitle } from "../lib/store";
import { AddSource } from "./Workflows";

const presets: Record<string, string[]> = {
  codex: ["codex", "exec", "--sandbox", "workspace-write", "-"],
  gemini: ["gemini", "--yolo", "-p", "{{prompt}}"],
  opencode: ["opencode", "run", "{{prompt}}"],
};

/** Splits a command as a shell would, for simple quoting. */
export const splitArgs = (s: string) => (s.match(/"[^"]*"|'[^']*'|\S+/g) ?? []).map((a) => a.replace(/^(["'])(.*)\1$/, "$2"));
const joinArgs = (a: string[]) => a.map((x) => (/\s/.test(x) || x === "" ? `"${x}"` : x)).join(" ");

function Harnesses({ config, found, plugins, save }: { config: Config; found: Record<string, boolean>; plugins?: HarnessPlugin[]; save: (c: Partial<Config>) => Promise<boolean> }) {
  const all = config.harnesses ?? {};
  const byName = new Map((plugins ?? []).map((p) => [p.name, p]));
  const piPlugin = byName.get("pi");
  const piModels = piPlugin?.models ?? routers;
  const piShorthands = piPlugin?.shorthands ?? ["haiku", "sonnet", "opus"];
  const [name, setName] = useState("");
  const [command, setCommand] = useState("");
  const [models, setModels] = useState(config.pi_models ?? {});
  const [free, setFree] = useState(() => [0, 1, 2].map((i) => config.free_models?.[i] ?? ""));
  const freeList = free.map((m) => m.trim()).filter(Boolean);
  const modelsChanged = piShorthands.some((m) => (models[m] ?? "") !== (config.pi_models?.[m] ?? "")) || freeList.join("\n") !== (config.free_models ?? []).join("\n");
  const { [name]: _, ...others } = all;
  return (
    <section className="panel">
      <h2>Harnesses</h2>
      <p className="muted">
        The programs that run agent steps. Claude Code and Pi are built in. Any other command can be added: it receives the prompt on standard input, or wherever you write <code>{"{{prompt}}"}</code>, and its standard output becomes the result.
      </p>
      <ul className="rows">
        {harnessNames(config, undefined, plugins).map((h) => {
          const plugin = byName.get(h);
          const desc = all[h] ? joinArgs(all[h].command) : plugin?.command?.length ? joinArgs(plugin.command) : plugin?.source === "user" ? "Plugin" : "Built in";
          return (
          <li key={h}>
            <strong>{harnessLabel(h, plugins)}</strong>
            <code>{desc}</code>
            {found[h] ? <StatusBadge status="succeeded">Installed</StatusBadge> : <StatusBadge status="failed">Not found</StatusBadge>}
            {h === config.default_harness ? (
              <span className="muted">Default</span>
            ) : (
              <>
                <Button tip="Use it for every agent step that does not name a harness. You can still choose another when you start a run" onClick={() => save({ default_harness: h })}>Make default</Button>
                {all[h] && (
                  <ConfirmButton
                    kind="quiet"
                    icon={Trash2}
                    confirm="Remove?"
                    aria-label={`Remove ${h}`}
                    tip={`Remove ${h} from Workstream. The program itself is not touched`}
                    onClick={() => {
                      const { [h]: _gone, ...rest } = all;
                      return save({ harnesses: rest });
                    }}
                  />
                )}
              </>
            )}
          </li>
          );
        })}
      </ul>
      {builtInPi(config, "pi", plugins) && (
        <>
          <h3>Models for Pi</h3>
          <p className="muted">Workflows ask for models by these names. Give the Pi model to use for each, such as openrouter/auto-code@low for haiku. Blank uses Pi's default.</p>
          <div className="decision-fields">
            {piShorthands.map((m) => (
              <Labelled key={m} label={m}>
                <ModelInput choices={piModels} className="mono" value={models[m] ?? ""} onChange={(e) => setModels({ ...models, [m]: e.target.value })} placeholder="Pi's default" />
              </Labelled>
            ))}
          </div>
          <h3>Free models</h3>
          <p className="muted">Used in place of openrouter/free: the first one, falling back to the others when it is rate limited. Names look like openrouter/vendor/model:free. Leave blank to let OpenRouter pick at random.</p>
          <div className="decision-fields">
            {["First", "Second", "Third"].map((label, i) => (
              <Labelled key={label} label={label}>
                <input className="mono" value={free[i]} onChange={(e) => setFree(free.map((m, j) => (j === i ? e.target.value : m)))} spellCheck={false} />
              </Labelled>
            ))}
          </div>
          <Button tip={modelsChanged ? undefined : "There is nothing to save"} disabled={!modelsChanged} onClick={() => save({ pi_models: models, free_models: freeList })}>
            Save models
          </Button>
        </>
      )}
      <h3>Add a harness</h3>
      <div className="inline-form">
        <Labelled label="Name" tip="What to call it in workflows and when starting a run">
          <input value={name} onChange={(e) => setName(e.target.value)} spellCheck={false} placeholder="codex" />
        </Labelled>
        <Labelled label="Command" tip="The program and its arguments. {{prompt}} and {{model}} are filled in">
          <input className="mono" value={command} onChange={(e) => setCommand(e.target.value)} spellCheck={false} placeholder={joinArgs(presets.codex)} />
        </Labelled>
        <Button
          icon={Plus}
          disabled={!name.trim() || !command.trim()}
          onClick={async () => {
            if (await save({ harnesses: { ...others, [name.trim()]: { command: splitArgs(command) } } })) {
              setName("");
              setCommand("");
            }
          }}
        >
          Add
        </Button>
      </div>
      <p className="muted">
        Suggestions:{" "}
        {Object.entries(presets).map(([n, c]) => (
          <button
            key={n}
            type="button"
            className="link"
            onClick={() => {
              setName(n);
              setCommand(joinArgs(c));
            }}
          >
            {n}
          </button>
        ))}
        Check the flags against the version you install.
      </p>
    </section>
  );
}

function Ladder({ config, plugins, save }: { config: Config; plugins?: HarnessPlugin[]; save: (c: Partial<Config>) => Promise<boolean> }) {
  const [rows, setRows] = useState(config.ladder ?? []);
  const changed = JSON.stringify(rows) !== JSON.stringify(config.ladder ?? []);
  const set = (i: number, c: Partial<(typeof rows)[number]>) => setRows(rows.map((r, j) => (j === i ? { ...r, ...c } : r)));
  const move = (i: number, by: number) => {
    const next = [...rows];
    [next[i], next[i + by]] = [next[i + by], next[i]];
    setRows(next);
  };
  return (
    <section className="panel">
      <h2>Model ladder</h2>
      <p className="muted">
        Agents to try, cheapest first. A step whose model is <code>{ladderModel}</code> starts on the first and moves up when it fails.
      </p>
      <ul className="rows ladder">
        {rows.map((r, i) => (
          <li key={i}>
            <select aria-label={`Rung ${i + 1} harness`} value={r.harness} onChange={(e) => set(i, { harness: e.target.value })}>
              {harnessNames(config, r.harness, plugins).map((h) => (
                <option key={h} value={h}>
                  {harnessLabel(h, plugins)}
                </option>
              ))}
            </select>
            <ModelInput choices={modelChoices(config, r.harness, plugins).filter((c) => c.value !== ladderModel)} aria-label={`Rung ${i + 1} model`} value={r.model} onChange={(e) => set(i, { model: e.target.value })} />
            <Button kind="quiet" icon={ArrowUp} aria-label={`Move rung ${i + 1} up`} disabled={i === 0} onClick={() => move(i, -1)} />
            <Button kind="quiet" icon={ArrowDown} aria-label={`Move rung ${i + 1} down`} disabled={i === rows.length - 1} onClick={() => move(i, 1)} />
            <Button kind="quiet" icon={Trash2} aria-label={`Remove rung ${i + 1}`} onClick={() => setRows(rows.filter((_, j) => j !== i))} />
          </li>
        ))}
      </ul>
      <Button icon={Plus} onClick={() => setRows([...rows, { harness: config.default_harness, model: "" }])}>
        Add a rung
      </Button>
      <Button onClick={() => setRows(suggestedLadder)}>Use a suggested ladder</Button>
      <Button kind="primary" tip={changed ? undefined : "There is nothing to save"} disabled={!changed} onClick={() => save({ ladder: rows })}>
        Save ladder
      </Button>
    </section>
  );
}

export function SettingsPage() {
  const { attempt } = useStore();
  const settings = useLoad(() => get<Settings>("/settings"), []);
  const sources = useLoad(() => get<SourceStatus[]>("/sources"), []);
  const [form, setForm] = useState<Config | null>(null);
  const [adding, setAdding] = useState(false);
  const [missing, setMissing] = useState("scheduled_runs");
  const telemetry = useLoad(() => get<Telemetry>("/telemetry"), []);
  useTitle("Settings");
  useEffect(() => {
    if (settings.data) setForm(settings.data.config);
  }, [settings.data]);
  if (settings.error) return <PageFailure>{settings.error}</PageFailure>;
  if (!form || !settings.data) return null;

  const saved = settings.data.config;
  const save = (c: Partial<Config>) => attempt(() => put("/settings", { ...saved, ...c }).then(settings.reload), "Saved");
  const edit = (c: Partial<Config>) => setForm({ ...form, ...c });
  const changed = (["projects_dir", "editor", "default_model", "decision_harness", "decision_model", "max_parallel", "max_parallel_free", "run_budget_usd"] as const).some((k) => form[k] !== saved[k]);

  return (
    <div className="page">
      <header className="page-head">
        <h1>Settings</h1>
      </header>

      <section className="panel">
        <h2>Workflow sources</h2>
        <ul className="rows">
          {sources.data?.map((s) => (
            <li key={s.name}>
              <FolderGit2 size={16} />
              <strong>{s.name}</strong>
              <code title={s.dir}>{s.url ?? tilde(s.dir)}</code>
              {s.error ? <StatusBadge status="failed">Missing</StatusBadge> : <span className="muted">{plural(s.workflows, "workflow")}</span>}
              <ConfirmButton kind="quiet" icon={Trash2} confirm="Remove? Files are kept" aria-label={`Remove ${s.name}`} tip="Stop showing its workflows. Files are kept" onClick={() => attempt(() => del(`/sources/${s.name}`), "Source removed").then(sources.reload)} />
            </li>
          ))}
        </ul>
        <Button icon={Plus} tip="Add a git repo or folder of workflows" onClick={() => setAdding(true)}>
          Add a source
        </Button>
      </section>

      <section className="panel">
        <h2>General</h2>
        <Labelled label="Projects folder" help="New projects are created here, and repos found here are offered when you start a run.">
          <input value={form.projects_dir} onChange={(e) => edit({ projects_dir: e.target.value })} spellCheck={false} />
        </Labelled>
        <Labelled label="Default model" help="For steps that do not name one. Leave empty to use the harness's own default.">
          <ModelInput choices={modelChoices(saved, saved.default_harness, settings.data?.plugins)} value={form.default_model} onChange={(e) => edit({ default_model: e.target.value })} />
        </Labelled>
        <Labelled label="Yolo decision harness" help="Who decides handoffs and answers questions in Yolo mode.">
          <select value={form.decision_harness} onChange={(e) => edit({ decision_harness: e.target.value })}>
            <option value="">{form.decision_model ? "The default harness" : "Same as the step"}</option>
            {harnessNames(saved, undefined, settings.data?.plugins).map((h) => (
              <option key={h} value={h}>
                {harnessLabel(h, settings.data?.plugins)}
              </option>
            ))}
          </select>
        </Labelled>
        <Labelled label="Yolo decision model" help="A cheap model is usually enough. Leave both empty to use each step's own agent.">
          <ModelInput choices={modelChoices(saved, form.decision_harness || saved.default_harness, settings.data?.plugins)} value={form.decision_model} onChange={(e) => edit({ decision_model: e.target.value })} />
        </Labelled>
        <Labelled label="Agents at once" help="Extra agents wait for a free place.">
          <input type="number" min={1} max={16} value={form.max_parallel} onChange={(e) => edit({ max_parallel: Number(e.target.value) })} />
        </Labelled>
        <Labelled label="Free agents at once" help="Of those, how many may use free models. OpenRouter limits all free models together to 20 requests a minute.">
          <input type="number" min={1} max={16} value={form.max_parallel_free} onChange={(e) => edit({ max_parallel_free: Number(e.target.value) })} />
        </Labelled>
        <Labelled label="Spending cap ($)" help="The most a new run and its child runs may spend, at API prices. 0 means no cap.">
          <input type="number" min={0} step="any" value={form.run_budget_usd} onChange={(e) => edit({ run_budget_usd: Number(e.target.value) })} />
        </Labelled>
        <Labelled label="Editor command" help="Used by “Open in editor”.">
          <input value={form.editor} onChange={(e) => edit({ editor: e.target.value })} spellCheck={false} />
        </Labelled>
        <Button kind="primary" tip={changed ? undefined : "There is nothing to save"} disabled={!changed} onClick={() => save(form)}>
          Save changes
        </Button>
        <hr />
        <Labelled label="Terminal" help={saved.terminal === "herdr" ? "Each run with agent steps gets a space in Herdr, and taking over an agent opens a tab in it." : "Used by “Open in terminal” and “Take over in terminal”. Opens whichever app your Mac uses for .command files."}>
          <select value={saved.terminal} onChange={(e) => save({ terminal: e.target.value as Config["terminal"] })}>
            <option value="system">Your Mac's default</option>
            <option value="herdr" disabled={!settings.data.herdr}>
              Herdr{settings.data.herdr ? "" : " (not installed)"}
            </option>
          </select>
        </Labelled>
        <Switch tip="Uses macOS notifications" checked={saved.notifications} onChange={(v) => save({ notifications: v })}>
          Notify me when a run needs me, fails or finishes
        </Switch>
        <div className="labelled">
          <Switch checked={saved.claude_hooks} onChange={(v) => save({ claude_hooks: v })}>
            Run my Claude Code hooks inside steps
          </Switch>
          <span className="help">Off by default, because plugins that tell Claude to check with you first can stall unattended steps. CLAUDE.md and permission rules always apply. Your skills and MCP servers load only in steps with integrations: true.</span>
        </div>
      </section>

      <section className="panel">
        <h2>Local usage telemetry</h2>
        <p className="muted">Optional coarse counts of workflow shapes, outcomes, authoring and actions. Stored only on this computer; nothing is uploaded. No workflow content, names, paths or identifiers are collected. Turning this off keeps existing counts until you clear them.</p>
        <Switch checked={saved.telemetry} onChange={(v) => save({ telemetry: v })}>Collect local usage counts</Switch>
        <details>
          <summary onClick={() => telemetry.reload()}>Inspect counts</summary>
          {telemetry.error ? <p>{telemetry.error}</p> : <pre>{JSON.stringify(telemetry.data, null, 2)}</pre>}
        </details>
        <div className="inline-form">
          <Button onClick={() => attempt(async () => {
            const data = await get<Telemetry>("/telemetry");
            const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: "application/json" }));
            const a = document.createElement("a");
            a.href = url;
            a.download = "workstream-telemetry.json";
            a.click();
            setTimeout(() => URL.revokeObjectURL(url), 1000);
          })}>Export JSON</Button>
          <ConfirmButton confirm="Clear counts?" onClick={() => attempt(() => del("/telemetry"), "Counts cleared").then(telemetry.reload)}>Clear counts</ConfirmButton>
        </div>
        <Labelled label="What’s missing?" help="Optional fixed-choice count, stored locally with the other telemetry.">
          <select value={missing} onChange={(e) => setMissing(e.target.value)} disabled={!saved.telemetry}>
            <option value="scheduled_runs">Scheduled runs</option>
            <option value="reusable_steps">Reusable steps</option>
            <option value="inputs_integrations">More inputs or integrations</option>
            <option value="other">Other</option>
          </select>
        </Labelled>
        <Button disabled={!saved.telemetry} tip={!saved.telemetry ? "Enable local usage counts first" : undefined} onClick={() => attempt(() => post("/telemetry/missing", { choice: missing }), "Choice recorded").then(telemetry.reload)}>Record choice</Button>
      </section>

      <ClaudeUsagePanel />

      <Ladder config={saved} plugins={settings.data.plugins} save={save} />

      <Harnesses config={saved} found={settings.data.found} plugins={settings.data.plugins} save={save} />
      <p className="muted">Data is kept in {tilde(settings.data.home)}</p>

      {adding && (
        <AddSource
          onClose={() => setAdding(false)}
          onDone={() => {
            setAdding(false);
            sources.reload();
          }}
        />
      )}
    </div>
  );
}
