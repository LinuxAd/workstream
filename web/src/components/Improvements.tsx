import { Check, Lightbulb, RotateCcw, X } from "lucide-react";
import { post, type Run, type Suggestion } from "../lib/api";
import { money, tilde } from "../lib/format";
import { harnessLabel } from "../lib/harness";
import { useStore } from "../lib/store";
import { Changes } from "./Diff";
import { Button, Empty, Failure } from "./ui";

/** Lasting improvements to the workflow and its context files, found in what a person asked to change during the run. */
export function Improvements({ run }: { run: Run }) {
  const { attempt } = useStore();
  const { review } = run;
  const looking = review?.status === "running";
  const finished = run.status !== "running" && run.status !== "waiting";
  const look = (label: string, primary = false) => (
    <Button
      kind={primary ? "primary" : undefined}
      icon={primary ? Lightbulb : RotateCcw}
      disabled={!finished}
      tip={finished ? "The agent that acted on your requests reads them again, with the workflow and context files as they are now. Suggestions you have not decided on are replaced" : "Wait for the run to finish"}
      onClick={() => attempt(() => post(`/runs/${run.id}/suggestions`))}
    >
      {label}
    </Button>
  );
  if (!review) {
    return (
      <Empty title="You asked for changes during this run">
        <p>An agent can read your requests and suggest edits to the workflow and its context files, so that the next run does not need them. Nothing is edited unless you apply it.</p>
        {look("Look for improvements", true)}
      </Empty>
    );
  }
  const { suggestions } = review;
  const agent = [harnessLabel(review.harness), review.model, review.cost_usd && money(review.cost_usd)].filter(Boolean).join(" · ");
  return (
    <div className="improvements">
      <header className="changes-head">
        <p>
          {looking ? "Looking for lasting improvements in what you asked to change…" : "Suggested from what you asked to change, so that the next run does not need it."} <span className="muted">{agent}</span>
        </p>
        {review.status === "succeeded" && look("Look again")}
      </header>
      {review.status === "failed" && (
        <>
          <Failure>Could not look for improvements: {review.error}</Failure>
          <div>{look("Try again")}</div>
        </>
      )}
      {review.status === "succeeded" && !suggestions.length && <Empty title="Nothing lasting found">Your requests look specific to this run, or the workflow already covers them.</Empty>}
      {suggestions.map((s) => (
        <SuggestionCard key={s.id} run={run.id} suggestion={s} busy={looking} />
      ))}
    </div>
  );
}

function SuggestionCard({ run, suggestion: s, busy }: { run: string; suggestion: Suggestion; busy: boolean }) {
  const { attempt } = useStore();
  const act = (action: string, done: string) => () => attempt(() => post(`/runs/${run}/suggestions/${s.id}/${action}`), done);
  return (
    <article className={`suggestion ${s.state ?? ""}`}>
      <h3>{s.title}</h3>
      <p>{s.reason}</p>
      <blockquote>{s.quote}</blockquote>
      <Changes changes={s.changes.map((c) => ({ ...c, path: tilde(c.path) }))} />
      {s.state ? (
        <p className="muted">{s.state === "applied" ? "Applied. Edits to a workflow wait on the Workflows page for you to commit." : "Dismissed"}</p>
      ) : (
        <footer>
          <Button kind="primary" icon={Check} disabled={busy} tip="Make these edits to your files now. Nothing is committed" onClick={act("apply", "Suggestion applied")}>
            Apply
          </Button>
          <Button icon={X} disabled={busy} tip="Leave the files as they are" onClick={act("dismiss", "Suggestion dismissed")}>
            Dismiss
          </Button>
        </footer>
      )}
    </article>
  );
}
