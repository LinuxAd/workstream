import { Play } from "lucide-react";
import { useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { Flow } from "../components/Flow";
import { ModelInput } from "../components/ModelInput";
import { Button, Failure, FieldForm, Labelled, PageFailure, Switch } from "../components/ui";
import { type Detail, get, post, type Run, type Settings, type Workflow } from "../lib/api";
import { slug, tilde } from "../lib/format";
import { commandUsesModel, enforces, harnessLabel, harnessNames, modelChoices, modelHelp } from "../lib/harness";
import { useLoad, useStore, useTitle } from "../lib/store";

interface Repo {
  name: string;
  path: string;
}

export function StartPage() {
  const { source, name } = useParams();
  const from = useSearchParams()[0].get("from");
  const { data, error } = useLoad(async () => {
    const [detail, settings, repos, previous] = await Promise.all([
      get<Detail>(`/workflows/${source}/${name}`),
      get<Settings>("/settings"),
      get<Repo[]>("/repos"),
      from ? get<Run>(`/runs/${from}`) : null,
    ]);
    return { detail, settings, repos, previous };
  }, [source, name, from]);
  useTitle(data?.detail.workflow?.name ?? "Start a run");
  if (error) return <PageFailure>{error}</PageFailure>;
  if (!data) return null;
  const { detail } = data;
  if (!detail.workflow || detail.issues.length) {
    return (
      <PageFailure>
        This workflow has a problem, so it cannot run: {detail.issues[0]?.message}. <Link to={`/workflows/${detail.id}`}>Fix it in the builder</Link>
      </PageFailure>
    );
  }
  return <StartForm key={detail.id} {...data} workflow={detail.workflow} source={source!} name={name!} />;
}

function StartForm({ workflow: w, settings, repos, previous, source, name }: { workflow: Workflow; settings: Settings; repos: Repo[]; previous: Run | null; source: string; name: string }) {
  const navigate = useNavigate();
  const { attempt } = useStore();
  const inputs = w.inputs ?? [];
  const [values, setValues] = useState<Record<string, string>>(previous?.inputs ?? {});
  const [project, setProject] = useState<string | null>(null);
  const [repo, setRepo] = useState(() => previous?.workspace.repo ?? (previous?.workspace.type === "repo" ? previous.workspace.path : localStorage.getItem("last-repo")) ?? "");
  const [inPlace, setInPlace] = useState(previous?.workspace.type === "repo" && !previous.workspace.repo);
  const [yolo, setYolo] = useState(false);
  const [cap, setCap] = useState(String(settings.config.run_budget_usd || ""));

  const subject = inputs.map((f) => (f.type === "text" || f.type === "string" ? values[f.id] : "")).find((v) => v?.trim()) ?? "";
  const projectName = project ?? slug(subject);
  const missing = inputs.find((f) => f.required && !(values[f.id] ?? f.default ?? "").trim());
  const blocked = missing ? "Fill in what is required first" : w.workspace === "new" && !projectName ? "Name the project" : w.workspace === "repo" && !repo.trim() ? "Choose a repo" : null;
  const known = repos.some((r) => r.path === repo);
  const [other, setOther] = useState(repo !== "" && !known);
  const full = w.steps.filter((s) => (s.permissions ?? w.defaults.permissions) === "full" && s.type === "agent");

  const usual = w.defaults.harness || settings.config.default_harness;
  const harnesses = harnessNames(settings.config);
  const [harness, setHarness] = useState(() => {
    const before = previous?.workflow.defaults.harness ?? "";
    return before !== w.defaults.harness && harnesses.includes(before) ? before : "";
  });
  const [model, setModel] = useState(() => {
    const before = previous?.workflow.defaults.model ?? "";
    const previousHarness = previous?.workflow.defaults.harness ?? "";
    const removed = previousHarness !== "" && previousHarness !== w.defaults.harness && !harnesses.includes(previousHarness);
    return !removed && before !== w.defaults.model ? before : "";
  });
  const orchestrator = w.steps.some((s) => s.type === "foreach");
  const [launchHarness, setLaunchHarness] = useState(previous?.launch_agent?.harness ?? "");
  const [launchModel, setLaunchModel] = useState(previous?.launch_agent?.model ?? "");
  const defaultLaunchHarness = harness || usual || "claude";
  const selectedLaunchHarness = launchHarness || defaultLaunchHarness;
  const launchUsesModel = commandUsesModel(settings.config, selectedLaunchHarness);
  const effectiveLaunchModel = launchUsesModel ? launchModel.trim() : "";
  const launchAgent = orchestrator && (launchHarness || effectiveLaunchModel)
    ? { harness: selectedLaunchHarness, model: effectiveLaunchModel }
    : undefined;
  const agents = w.steps.filter((s) => s.type === "agent");
  const fixed = agents.filter((s) => s.harness && s.harness !== (harness || usual));
  const unlimited = agents.filter((s) => {
    const limit = s.permissions ?? w.defaults.permissions ?? "";
    return !s.harness && ["read", "edit"].includes(limit) && !enforces(settings.config, harness || usual, limit);
  });

  const cautions = [
    unlimited.length > 0 && `${harnessLabel(harness || usual)} does not enforce the permissions of these steps. They can do anything, though the workflow limits them: ${unlimited.map((s) => s.name).join(", ")}.`,
    fixed.length > 0 && `These steps name their own harness and keep it: ${fixed.map((s) => `${s.name} (${harnessLabel(s.harness!)})`).join(", ")}.`,
  ].filter(Boolean);

  const start = () =>
    attempt(async () => {
      if (repo) localStorage.setItem("last-repo", repo);
      const { id } = await post<{ id: string }>("/runs", { source, name, inputs: values, project: projectName, repo, in_place: inPlace, harness, model, launch_agent: launchAgent, yolo, budget_usd: Number(cap) });
      navigate(`/runs/${id}`);
    });

  return (
    <div className="page wide start">
      <form
        onSubmit={(e) => e.preventDefault()}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && !blocked) start();
        }}
      >
        <header>
          <h1>{w.name}</h1>
          <p className="lede">{w.description}</p>
        </header>

        <FieldForm fields={inputs} values={values} autoFocus onChange={(id, v) => setValues((o) => ({ ...o, [id]: v }))} />

        {w.workspace === "new" && (
          <Labelled label="Project name" help={projectName ? `Creates ${tilde(settings.projects_path)}/${slug(projectName, 20)}` : "Used as the folder name"}>
            <input value={projectName} onChange={(e) => setProject(e.target.value)} spellCheck={false} />
          </Labelled>
        )}
        {w.workspace === "repo" && (
          <>
            <Labelled label="Repo to work in" required>
              <select
                value={other ? "other" : repo}
                onChange={(e) => {
                  setOther(e.target.value === "other");
                  setRepo(e.target.value === "other" ? "" : e.target.value);
                }}
              >
                <option value="">Choose…</option>
                {repos.map((r) => (
                  <option key={r.path} value={r.path}>
                    {r.name}
                  </option>
                ))}
                <option value="other">Somewhere else…</option>
              </select>
            </Labelled>
            {other && (
              <Labelled label="Path to the repo">
                <input value={repo} onChange={(e) => setRepo(e.target.value)} placeholder="~/code/my-project" spellCheck={false} />
              </Labelled>
            )}
            <div className="labelled">
              <Switch tip="Lets you carry on working in the repo while agents work on their own copy" checked={!inPlace} onChange={(v) => setInPlace(!v)}>
                Keep it separate from my working copy
              </Switch>
              <span className="help">
                {inPlace
                  ? "Agents will edit the files in your working copy directly, on the branch that is checked out."
                  : "Works in a git worktree on a new branch, starting from your last commit. Uncommitted changes are not included. If the repo has a .worktree-setup script, it runs first."}
              </span>
            </div>
          </>
        )}
        {agents.length > 0 && (
          <div className="decision-fields">
            <Labelled
              label="Harness"
              tip="The program that runs the agent steps of this run. Add others in Settings"
              help={launchAgent ? undefined : cautions.join(" ")}
            >
              <select
                value={harness}
                onChange={(e) => {
                  setHarness(e.target.value);
                  setModel("");
                }}
              >
                <option value="">Default ({harnessLabel(usual)})</option>
                {harnesses
                  .filter((h) => h !== usual)
                  .map((h) => (
                    <option key={h} value={h} disabled={!settings.found[h]}>
                      {harnessLabel(h)}
                      {settings.found[h] ? "" : " (not installed)"}
                    </option>
                  ))}
              </select>
            </Labelled>
            <Labelled label="Model" help={`${modelHelp(settings.config, harness || usual, (!harness || harness === usual) ? w.defaults.model : undefined)} Steps with their own model keep it.`}>
              <ModelInput choices={modelChoices(settings.config, harness || usual)} aria-label="Run model" value={model} onChange={(e) => setModel(e.target.value)} placeholder={(!harness || harness === usual) && w.defaults.model ? w.defaults.model : "Harness default"} />
            </Labelled>
          </div>
        )}
        {orchestrator && <>
          <Labelled label="Override harness for this run and its children" help="Optional: replaces pinned harnesses and models in this run and all descendant runs. Command harnesses may not enforce step permission settings.">
            <select value={launchHarness} onChange={(e) => {
              const next = e.target.value;
              setLaunchHarness(next);
              if (!commandUsesModel(settings.config, next || defaultLaunchHarness)) setLaunchModel("");
            }}>
              <option value="">No harness override (default: {harnessLabel(defaultLaunchHarness)})</option>
              {harnessNames(settings.config, previous?.launch_agent?.harness).map((h) => (
                <option key={h} value={h} disabled={!settings.found[h] && h !== launchHarness}>
                  {harnessLabel(h)}{settings.found[h] ? "" : " (not installed)"}
                </option>
              ))}
            </select>
          </Labelled>
          {launchUsesModel && <Labelled label="Override model" help={modelHelp(settings.config, selectedLaunchHarness) + (!launchHarness ? " Entering a model also selects the displayed default harness." : "")}>
            <ModelInput choices={modelChoices(settings.config, selectedLaunchHarness)} value={launchModel} onChange={(e) => setLaunchModel(e.target.value)} placeholder="Use harness default" />
          </Labelled>}
        </>}
        {full.length > 0 && <Failure>These steps run without any permission checks: {full.map((s) => s.name).join(", ")}</Failure>}

        {agents.length + Number(orchestrator) > 0 && (
          <Labelled label="Spending cap ($)" help="The most this run and its child runs may spend, at API prices. Leave empty for no cap. Command harnesses report no cost, so the cap cannot see them.">
            <input type="number" min={0} step="any" value={cap} onChange={(e) => setCap(e.target.value)} placeholder="No cap" />
          </Labelled>
        )}

        <div className="labelled">
          <Switch checked={yolo} onChange={setYolo} tip="Let an agent make decisions instead of asking you">Yolo mode</Switch>
          <span className="help">An agent will review handoffs, fill forms and answer questions without you, including in child runs. It may make consequential decisions and incur extra cost. Runs can still fail.</span>
        </div>

        <footer className="start-foot">
          <Button kind="primary" icon={Play} tip={blocked ?? "Start the run. You can leave this page while it works"} disabled={!!blocked} onClick={start}>
            Start
          </Button>
          <span className="muted">{blocked ?? "⌘ Enter"}</span>
        </footer>
      </form>
      <aside>
        <h2>What will happen</h2>
        <Flow steps={w.steps} />
      </aside>
    </div>
  );
}
