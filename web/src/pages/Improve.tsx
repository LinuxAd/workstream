import { Wrench } from "lucide-react";
import { useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { DraftAgentFields } from "../components/DraftAgentFields";
import { AutoTextarea, Button, Failure, Labelled } from "../components/ui";
import { type AgentChoice, get, improveID, post, type Settings } from "../lib/api";
import { tilde } from "../lib/format";
import { harnessLabel } from "../lib/harness";
import { useClock, useLoad, useStore, useTitle } from "../lib/store";
import { RunRow } from "./Runs";

export function ImprovePage() {
  const { runs, attempt } = useStore();
  const navigate = useNavigate();
  // Run again brings the earlier request and agent with it.
  const earlier: { request?: string; agent?: AgentChoice } = useLocation().state ?? {};
  const [request, setRequest] = useState(earlier.request ?? "");
  const [picked, setPicked] = useState<AgentChoice>(earlier.agent ?? { harness: "" });
  const [busy, setBusy] = useState(false);
  const { data, error } = useLoad(() => get<Required<AgentChoice> & { repo?: string; problem?: string }>("/improve"), []);
  const { data: settings, error: settingsError } = useLoad(() => get<Settings>("/settings"), []);
  const now = useClock(true);
  useTitle("Improve");

  const problem = error ?? data?.problem ?? settingsError;
  // An earlier run's harness may have been removed since.
  const agent = settings && picked.harness && !(picked.harness in settings.found) ? { harness: "" } : picked;
  const harness = agent.harness || data?.harness;
  const recent = runs?.filter((r) => r.workflow_id === improveID).slice(0, 10) ?? [];
  const missing = harness && settings?.found[harness] === false ? `${harnessLabel(harness, settings.plugins)} is not installed. Choose another harness` : null;
  const reason = missing ?? (request.trim() ? null : "Describe the change first");
  const blocked = busy || !!reason;
  const submit = async () => {
    setBusy(true);
    await attempt(async () => {
      const { id } = await post<{ id: string }>("/improve", { request, ...agent });
      navigate(`/runs/${id}`);
    });
    setBusy(false);
  };

  return (
    <div className="page">
      <header>
        <h1>Improve Workstream</h1>
        <p className="lede">Ask for a small change to this app. One quick agent makes it, with no plan, then shows you the diff. For anything bigger, run a normal workflow on the repo.</p>
      </header>
      {problem && <Failure>{problem}</Failure>}
      <form
        className="panel improve"
        onSubmit={(e) => e.preventDefault()}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && !blocked) submit();
        }}
      >
        <Labelled
          label="What should change?"
          help={`If the tests and a browser check pass, you approve the diff. The change is then committed to main in ${data?.repo ? tilde(data.repo) : "your copy of the repo"}, pushed to origin/main, and installed. Restart Workstream to use it.`}
        >
          <AutoTextarea autoFocus rows={4} value={request} placeholder="Show the branch name on each run in the list" onChange={(e) => setRequest(e.target.value)} />
        </Labelled>
        {data && settings && (
          <DraftAgentFields settings={settings} value={agent} onChange={setPicked} disabled={busy} fallback={data} help="Makes this change, and any fixes to it. The default is quick and cheap." />
        )}
        <footer className="start-foot">
          <Button kind="primary" icon={Wrench} tip={reason ?? "Start the change. You can leave this page while it works"} disabled={blocked} onClick={submit}>
            Submit
          </Button>
          <span className="muted">{missing ?? "⌘ Enter"}</span>
        </footer>
      </form>
      {recent.length > 0 && (
        <section className="group">
          <h2>Recent changes</h2>
          {recent.map((r) => (
            <RunRow key={r.id} run={r} now={now} />
          ))}
        </section>
      )}
    </div>
  );
}
