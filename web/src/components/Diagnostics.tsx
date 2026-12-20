import { useEffect, useState } from "react";
import { type AgentEvent, get } from "../lib/api";
import { duration } from "../lib/format";

interface Process {
  pid: number;
  ppid: number;
  elapsed: string;
  command: string;
  depth: number;
}

/** A live snapshot, not a history or a way to stop individual processes. */
export function Diagnostics({ run, step, attempt, started, events, now }: { run: string; step: string; attempt: number; started: string; events: AgentEvent[]; now: number }) {
  const [open, setOpen] = useState(false);
  const [processes, setProcesses] = useState<Process[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!open) return;
    let live = true;
    const load = () => get<Process[]>(`/runs/${run}/steps/${step}/attempts/${attempt}/processes`).then(
      (data) => { if (live) { setProcesses(data); setError(""); } },
      (e: Error) => { if (live) setError(e.message); },
    );
    load();
    const timer = window.setInterval(load, 5000);
    return () => { live = false; clearInterval(timer); };
  }, [open, run, step, attempt]);
  const last = events.at(-1)?.at ?? started;
  const quiet = now - Date.parse(last) >= 30_000;
  return (
    <div className="diagnostics">
      {quiet && <p>No {events.length ? "recorded activity" : "output recorded"} for {duration(last, undefined, now)}. This does not necessarily mean the step is stalled.</p>}
      <details open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
        <summary>Inspect live processes</summary>
        <p>Current processes only, refreshed every 5 seconds. Command arguments may contain private information.</p>
        {error ? <p>Could not inspect processes: {error}</p> : processes === null ? <p>Loading…</p> : processes.length === 0 ? (
          <p>No active process reported. The step may be starting, waiting for a slot, or finishing.</p>
        ) : (
          <ol className="process-list">
            {processes.map((p) => (
              <li key={p.pid} style={{ marginLeft: `${Math.min(p.depth, 8) * 16}px` }}>
                <span>PID {p.pid} · running {p.elapsed}</span>
                <pre>{p.command.replaceAll("\\012", "\n")}</pre>
              </li>
            ))}
          </ol>
        )}
        <p>Showing up to 200 processes; commands may be shortened. Processes can start or exit between snapshots.</p>
      </details>
    </div>
  );
}
