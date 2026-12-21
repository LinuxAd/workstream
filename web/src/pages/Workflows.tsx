import { CloudUpload, FolderGit2, GitBranch, Pencil, Play, Plus, RefreshCw, Sparkles } from "lucide-react";
import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { DraftAgentFields } from "../components/DraftAgentFields";
import { AutoTextarea, Button, CategoryGroups, Dialog, Empty, Failure, Labelled, PageFailure, StatusBadge, stepIcon } from "../components/ui";
import { type AgentChoice, type Entry, get, post, type Settings, type SourceStatus } from "../lib/api";
import { plural, tilde } from "../lib/format";
import { useDraft, useLoad, useStore, useTitle } from "../lib/store";

export function AddSource({ onDone, onClose }: { onDone: () => void; onClose: () => void }) {
  const [where, setWhere] = useState("");
  const [name, setName] = useState("");
  const { attempt } = useStore();
  const isURL = /^(https?|ssh|git):\/\/|^[^/~\s]+@[^/\s]+:/.test(where.trim());
  const add = async () => {
    if (await attempt(() => post("/sources", { name, [isURL ? "url" : "path"]: where }), "Source added")) onDone();
  };
  return (
    <Dialog title="Add a source" onClose={onClose}>
      <p className="muted">
        A source is a git repo or folder with a <code>workflows</code> folder of YAML files.
      </p>
      <Labelled label="Git URL or folder" help={where.trim() && (isURL ? "This will be cloned and kept in Workstream's data folder." : "This folder will be used where it is.")}>
        <input autoFocus value={where} onChange={(e) => setWhere(e.target.value)} placeholder="git@github.com:you/workflows.git" spellCheck={false} />
      </Labelled>
      <Labelled label="Name" help="Leave empty to use the repo's name.">
        <input value={name} onChange={(e) => setName(e.target.value)} spellCheck={false} />
      </Labelled>
      <p className="muted">Workflows can run commands on this computer, so only add sources you trust.</p>
      <footer>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" disabled={!where.trim()} onClick={add}>
          Add source
        </Button>
      </footer>
    </Dialog>
  );
}

function DraftDialog({ onClose }: { onClose: () => void }) {
  const [request, setRequest] = useDraft("draft-workflow");
  const [agent, setAgent] = useState<AgentChoice>({ harness: "" });
  const [busy, setBusy] = useState(false);
  const { data: settings, error } = useLoad(() => get<Settings>("/settings"), []);
  const { attempt } = useStore();
  const navigate = useNavigate();
  const go = () => {
    setBusy(true);
    return attempt(async () => {
      const { yaml } = await post<{ yaml: string }>("/draft", { request, ...agent });
      setRequest("");
      navigate("/workflows/new", { state: { yaml } });
    }).finally(() => setBusy(false));
  };
  return (
    <Dialog title="Draft a workflow with AI" onClose={onClose} wide>
      <Labelled label="What do you want to be able to repeat?" help="Describe it as you would to a colleague: what goes in, what comes out, and where you want a say.">
        <AutoTextarea
          autoFocus
          rows={6}
          value={request}
          disabled={busy}
          onChange={(e) => setRequest(e.target.value)}
          placeholder="Every Friday I write release notes for a repo. Read the merged commits since the last tag, draft notes for users, let me edit them, then commit them to CHANGELOG.md."
        />
      </Labelled>
      {error && <Failure>Could not load drafting settings: {error}</Failure>}
      {settings && <DraftAgentFields settings={settings} value={agent} onChange={setAgent} disabled={busy} />}
      <footer>
        {busy && <span className="muted">This usually takes under a minute.</span>}
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" icon={Sparkles} tip="Nothing is saved until you say so" disabled={busy || !settings || !request.trim()} onClick={go}>
          Draft it
        </Button>
      </footer>
    </Dialog>
  );
}

function PublishDialog({ source, onDone, onClose }: { source: SourceStatus; onDone: () => void; onClose: () => void }) {
  const [message, setMessage] = useState(source.changed.length === 1 ? `Update ${source.changed[0]}` : "Update workflows");
  const { attempt } = useStore();
  const verb = source.remote ? "Commit and push" : "Commit";
  return (
    <Dialog title={`${verb} to ${source.name}`} onClose={onClose}>
      <p>
        {plural(source.changed.length, "workflow")} changed: {source.changed.join(", ")}
      </p>
      <Labelled label="Commit message">
        <input autoFocus value={message} onChange={(e) => setMessage(e.target.value)} />
      </Labelled>
      <footer>
        <Button onClick={onClose}>Cancel</Button>
        <Button
          kind="primary"
          disabled={!message.trim()}
          onClick={async () => {
            if (await attempt(() => post(`/sources/${source.name}/publish`, { message }), source.remote ? "Pushed" : "Committed")) onClose();
            onDone();
          }}
        >
          {verb}
        </Button>
      </footer>
    </Dialog>
  );
}

function Card({ entry }: { entry: Entry }) {
  const w = entry.workflow;
  const broken = !w || entry.issues.length > 0;
  const navigate = useNavigate();
  return (
    <article className="card">
      <h3>{w?.name || entry.id.split("/")[1]}</h3>
      <p>{w?.description}</p>
      {broken ? (
        <p className="card-bad">
          <StatusBadge status="failed">Needs fixing</StatusBadge> {entry.issues[0]?.message}
        </p>
      ) : (
        <div className="shape" title={w.steps.map((s) => s.name).join(" → ")}>
          {w.steps.map((s) => {
            const Icon = stepIcon[s.type];
            return <Icon key={s.id} size={14} className={s.type} />;
          })}
          <span>
            {plural(w.steps.length, "step")}, {plural(w.steps.filter((s) => s.type === "handoff").length, "handoff")}
          </span>
        </div>
      )}
      <footer>
        {!broken && (
          <Button kind="primary" icon={Play} tip="Answer its questions, then start" onClick={() => navigate(`/start/${entry.id}`)}>
            Run
          </Button>
        )}
        <Button icon={Pencil} tip="Change its steps, prompts and handoffs" onClick={() => navigate(`/workflows/${entry.id}`)}>
          Edit
        </Button>
        <span className="tags">{w?.tags?.map((t) => <i key={t}>{t}</i>)}</span>
      </footer>
    </article>
  );
}

export function WorkflowsPage() {
  const { attempt } = useStore();
  const navigate = useNavigate();
  const [query, setQuery] = useState("");
  const [dialog, setDialog] = useState<"draft" | "source" | SourceStatus | null>(null);
  const { data, error, reload } = useLoad(async () => {
    const [entries, sources] = await Promise.all([get<Entry[]>("/workflows"), get<SourceStatus[]>("/sources")]);
    return { entries, sources };
  }, []);
  useTitle("Workflows");
  if (error) return <PageFailure>{error}</PageFailure>;
  if (!data) return null;

  const q = query.trim().toLowerCase();
  const matches = (e: Entry) => !q || [e.id, e.workflow?.name, e.workflow?.description, e.workflow?.category, ...(e.workflow?.tags ?? [])].some((t) => t?.toLowerCase().includes(q));
  const first = (e: Entry) => (e.workflow?.tags?.includes("start here") ? 0 : 1);

  return (
    <div className="page wide">
      <header className="page-head">
        <h1>Workflows</h1>
        {data.entries.length > 6 && <input type="search" placeholder="Search" aria-label="Search workflows" value={query} onChange={(e) => setQuery(e.target.value)} />}
        <Button icon={Sparkles} tip="Describe a task, and get a workflow to check and edit" onClick={() => setDialog("draft")}>
          Draft with AI
        </Button>
        <Button kind="primary" icon={Plus} tip={data.sources.length ? "Build one yourself, starting from a single step" : "Add a source first, so there is somewhere to save it"} disabled={!data.sources.length} onClick={() => navigate("/workflows/new")}>
          New workflow
        </Button>
      </header>

      {data.sources.length === 0 && (
        <Empty title="Add a source of workflows">
          <p>Workflows live in a git repo of their own, so you can version, share and edit them anywhere.</p>
          <Button kind="primary" icon={FolderGit2} onClick={() => setDialog("source")}>
            Add a source
          </Button>
        </Empty>
      )}

      {data.sources.map((s) => {
        const entries = data.entries.filter((e) => e.source === s.name && matches(e)).sort((a, b) => first(a) - first(b));
        return (
          <section key={s.name} className="source">
            <header>
              <FolderGit2 size={16} />
              <h2>{s.name}</h2>
              <span className="muted" title={s.dir}>
                {s.remote?.replace(/^(git@|https:\/\/)/, "").replace(/\.git$/, "") ?? tilde(s.dir)}
              </span>
              {s.branch && (
                <span className="muted">
                  <GitBranch size={13} /> {s.branch}
                </span>
              )}
              <span className="spacer" />
              {s.changed.length > 0 && (
                <Button icon={CloudUpload} tip={`Not committed yet: ${s.changed.join(", ")}`} onClick={() => setDialog(s)}>
                  {s.remote ? "Commit and push" : "Commit"} ({s.changed.length})
                </Button>
              )}
              {s.remote && s.changed.length === 0 && s.ahead > 0 && (
                <Button icon={CloudUpload} tip="Send your commits to the remote repo" onClick={() => attempt(() => post(`/sources/${s.name}/push`), "Pushed").then(reload)}>
                  Push {plural(s.ahead, "commit")}
                </Button>
              )}
              {s.remote && (
                <Button kind="quiet" icon={RefreshCw} tip="Fetch the latest workflows from the remote repo" onClick={() => attempt(() => post(`/sources/${s.name}/sync`), "Up to date").then(reload)}>
                  Sync
                </Button>
              )}
            </header>
            {s.error && <Failure>{s.error}</Failure>}
            <CategoryGroups items={entries} categoryOf={(e) => e.workflow?.category}>
              {(items) => (
                <div className="cards">
                  {items.map((e) => (
                    <Card key={e.id} entry={e} />
                  ))}
                </div>
              )}
            </CategoryGroups>
            {!s.error && entries.length === 0 && <p className="muted">{q ? "Nothing matches your search." : "No workflows here yet. Create one, or draft it with AI."}</p>}
          </section>
        );
      })}
      {data.sources.length > 0 && (
        <p className="muted">
          Add or remove sources in <Link to="/settings">Settings</Link>.
        </p>
      )}

      {dialog === "draft" && <DraftDialog onClose={() => setDialog(null)} />}
      {dialog === "source" && (
        <AddSource
          onClose={() => setDialog(null)}
          onDone={() => {
            setDialog(null);
            reload();
          }}
        />
      )}
      {dialog && typeof dialog === "object" && <PublishDialog source={dialog} onDone={reload} onClose={() => setDialog(null)} />}
    </div>
  );
}
