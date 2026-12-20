import { ChevronRight, FilePen, FileText, Globe, Search, SquareTerminal, TriangleAlert, Wrench } from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { type AgentEvent, get } from "../lib/api";
import { stripAnsi } from "../lib/format";
import { useStore } from "../lib/store";
import { Markdown } from "./Markdown";

/** Loads an attempt's events and keeps them up to date. */
export function useEvents(run: string, step: string, attempt: number) {
  const { listen } = useStore();
  const [events, setEvents] = useState<AgentEvent[] | null>(null);
  useEffect(() => {
    let live = true;
    setEvents(null);
    const merge = (more: AgentEvent[]) =>
      setEvents((old) => {
        const last = old?.at(-1)?.seq ?? 0;
        if (more.every((e) => e.seq > last)) return [...(old ?? []), ...more];
        const all = new Map([...(old ?? []), ...more].map((e) => [e.seq, e]));
        return [...all.values()].sort((a, b) => a.seq - b.seq);
      });
    const load = () =>
      get<AgentEvent[]>(`/runs/${run}/steps/${step}/attempts/${attempt}/events`).then(
        (all) => live && merge(all),
        () => live && setEvents((e) => e ?? []),
      );
    let queue: AgentEvent[] = [];
    let frame = 0;
    const stop = listen((u) => {
      if (u === null) return void load();
      if (u.event && u.run_id === run && u.step === step && u.attempt === attempt) {
        queue.push(u.event);
        frame ||= requestAnimationFrame(() => {
          frame = 0;
          merge(queue);
          queue = [];
        });
      }
    });
    load();
    return () => {
      live = false;
      cancelAnimationFrame(frame);
      stop();
    };
  }, [run, step, attempt, listen]);
  return events;
}

/** Follows new output while the reader is at the bottom. */
function useFollow(dep: unknown) {
  const ref = useRef<HTMLDivElement>(null);
  const stuck = useRef(true);
  useLayoutEffect(() => {
    if (stuck.current && ref.current) ref.current.scrollTop = ref.current.scrollHeight;
  }, [dep]);
  const onScroll = () => {
    const e = ref.current!;
    stuck.current = e.scrollHeight - e.scrollTop - e.clientHeight < 40;
  };
  return { ref, onScroll };
}

const icons: Record<string, typeof Wrench> = { Bash: SquareTerminal, Read: FileText, Write: FilePen, Edit: FilePen, Grep: Search, Glob: Search, WebSearch: Globe, WebFetch: Globe };
const verbs: Record<string, string> = { Bash: "Ran", Read: "Read", Write: "Wrote", Edit: "Edited", Grep: "Searched", Glob: "Found", WebSearch: "Searched the web", WebFetch: "Fetched", Task: "Asked a subagent", TodoWrite: "Updated its list", Skill: "Used skill", ToolSearch: "Looked up tools" };

function ToolCall({ call, result }: { call: AgentEvent; result?: AgentEvent }) {
  const Icon = icons[call.tool!] ?? Wrench;
  const name = call.tool!.replace(/^mcp__/, "").replaceAll("__", " ");
  const [open, setOpen] = useState(false);
  return (
    <details className={`tool ${result?.failed ? "failed" : ""} ${result ? "" : "pending"}`} onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>
        <Icon size={14} />
        <span className="verb">{verbs[name] ?? name}</span>
        <code>{call.text}</code>
        {result?.failed && <span className="tool-failed">failed</span>}
        <ChevronRight size={14} className="chevron" />
      </summary>
      {open && (
        <div className="tool-body">
          {call.detail && <pre className={call.tool === "Edit" ? "edit" : ""}>{call.tool === "Edit" ? colour(call.detail) : call.detail}</pre>}
          {result?.detail && <pre className="result">{stripAnsi(result.detail)}</pre>}
        </div>
      )}
    </details>
  );
}

const colour = (d: string) =>
  d.split("\n").map((l, i) => (
    <span key={i} className={l[0] === "+" ? "add" : "del"}>
      {l + "\n"}
    </span>
  ));

export function AgentActivity({ events, running }: { events: AgentEvent[]; running: boolean }) {
  const follow = useFollow(events);
  const results = useMemo(() => new Map(events.filter((e) => e.kind === "tool_result").map((e) => [e.call_id, e])), [events]);
  return (
    <div className="activity scroll" {...follow}>
      {events.map((e) => {
        switch (e.kind) {
          case "text":
            return <Markdown key={e.seq}>{e.text!}</Markdown>;
          case "tool":
            return <ToolCall key={e.seq} call={e} result={results.get(e.call_id)} />;
          case "tool_result":
            return null;
          default:
            return (
              <p key={e.seq} className={`notice ${e.kind}`}>
                <TriangleAlert size={14} /> {e.text}
              </p>
            );
        }
      })}
      {running && (
        <p className="working">
          <span /> {events.length ? "Working" : "Starting"}
        </p>
      )}
      {!running && events.length === 0 && <p className="muted">Nothing was recorded for this attempt.</p>}
    </div>
  );
}

export function Terminal({ events, running }: { events: AgentEvent[]; running: boolean }) {
  const follow = useFollow(events);
  const text = useMemo(() => events.map((e) => stripAnsi(e.text ?? "")).join("\n"), [events]);
  return (
    <div className="terminal scroll" {...follow}>
      <pre>
        {text || (running ? "" : "No output")}
        {running && <span className="cursor" />}
      </pre>
    </div>
  );
}
