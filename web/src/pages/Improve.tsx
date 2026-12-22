import { Wrench } from "lucide-react";
import { useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { AutoTextarea, Button, Failure, Labelled } from "../components/ui";
import { get, improveID, post } from "../lib/api";
import { tilde } from "../lib/format";
import { useClock, useLoad, useStore, useTitle } from "../lib/store";
import { RunRow } from "./Runs";

export function ImprovePage() {
  const { runs, attempt } = useStore();
  const navigate = useNavigate();
  // Run again brings the earlier request with it.
  const [request, setRequest] = useState<string>(useLocation().state ?? "");
  const [busy, setBusy] = useState(false);
  const { data, error } = useLoad(() => get<{ repo?: string; problem?: string }>("/improve"), []);
  const now = useClock(true);
  useTitle("Improve");

  const problem = error ?? data?.problem;
  const recent = runs?.filter((r) => r.workflow_id === improveID).slice(0, 10) ?? [];
  const blocked = busy || !request.trim();
  const submit = async () => {
    setBusy(true);
    await attempt(async () => {
      const { id } = await post<{ id: string }>("/improve", { request });
      navigate(`/runs/${id}`);
    });
    setBusy(false);
  };

  return (
    <div className="page">
      <header>
        <h1>Improve Workstream</h1>
        <p className="lede">Ask for a small change to this app. One quick, cheap agent makes it, with no plan, then shows you the diff. For anything bigger, run a normal workflow on the repo.</p>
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
        <footer className="start-foot">
          <Button kind="primary" icon={Wrench} tip={request.trim() ? "Start the change. You can leave this page while it works" : "Describe the change first"} disabled={blocked} onClick={submit}>
            Submit
          </Button>
          <span className="muted">⌘ Enter</span>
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
