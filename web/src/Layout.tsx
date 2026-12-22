import { Hand, Play, Settings, Trophy, Workflow, Wrench, Scale } from "lucide-react";
import { Link, NavLink, Outlet, useMatch } from "react-router-dom";
import { ClaudeUsageBanner } from "./components/ClaudeUsage";
import { Empty } from "./components/ui";
import { tip, Tips } from "./components/Tips";
import { useStore } from "./lib/store";

export function Layout() {
  const { runs, online } = useStore();
  const turn = runs?.filter((r) => r.status === "waiting") ?? [];
  const active = runs?.filter((r) => r.status === "running") ?? [];
  const here = useMatch("/runs/:id")?.params.id;
  return (
    <div className="app">
      <nav className="side">
        <Link to="/" className="brand">
          <img src="/icon.svg" alt="" width={26} height={26} />
          Workstream
        </Link>
        <NavLink to="/" end {...tip("Everything that needs you, is running or has finished")}>
          <Play size={16} /> Runs
          {turn.length > 0 && <span className="count turn">{turn.length}</span>}
        </NavLink>
        <NavLink to="/workflows" {...tip("Choose a workflow to run, or create and edit them")}>
          <Workflow size={16} /> Workflows
        </NavLink>
        <NavLink to="/improve" {...tip("Ask for a small change to Workstream itself")}>
          <Wrench size={16} /> Improve
        </NavLink>
        <NavLink to="/compare" {...tip("Give one task to several models and compare the results")}>
          <Scale size={16} /> Compare
        </NavLink>
        <NavLink to="/scoreboard" {...tip("How each model has done across all runs")}>
          <Trophy size={16} /> Scoreboard
        </NavLink>
        <NavLink to="/settings" {...tip("Sources, harnesses, terminal, editor and notifications")}>
          <Settings size={16} /> Settings
        </NavLink>
        {turn.length > 0 && (
          <section>
            <h2>Your turn</h2>
            {turn.map((r) => (
              <Link key={r.id} to={`/runs/${r.id}`} className={`side-run turn ${here === r.id ? "here" : ""}`} title={r.title}>
                <Hand size={14} />
                <span>{r.title}</span>
              </Link>
            ))}
          </section>
        )}
        {active.length > 0 && (
          <section>
            <h2>Running</h2>
            {active.map((r) => (
              <Link key={r.id} to={`/runs/${r.id}`} className={`side-run ${here === r.id ? "here" : ""}`} title={r.title}>
                <i className="pulse" />
                <span>{r.title}</span>
              </Link>
            ))}
          </section>
        )}
      </nav>
      <main>
        <ClaudeUsageBanner />
        {!online && <div className="offline">Not connected to Workstream. Start it again in your terminal and this page will catch up.</div>}
        <Outlet />
      </main>
      <Tips />
    </div>
  );
}

export function NotFound() {
  return (
    <Empty title="There is nothing at this address">
      <Link to="/">Go to your runs</Link>
    </Empty>
  );
}
