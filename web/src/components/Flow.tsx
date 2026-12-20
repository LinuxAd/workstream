import { Plus } from "lucide-react";
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import type { Status, StepDef } from "../lib/api";
import { tip } from "./Tips";
import { StatusIcon, stepIcon, stepNoun } from "./ui";

const H = 58;
const GAP_X = 10;
const LANE = 9;
const MIN_W = 104;

interface Props {
  steps: StepDef[];
  selected?: string | null;
  onSelect?: (id: string) => void;
  status?: (id: string) => Status | undefined;
  note?: (id: string) => string | undefined;
  bad?: Set<string>;
  /** Shows insert buttons. Null means "before the first step". */
  onInsert?: (after: string | null, at: HTMLElement) => void;
}

/** Puts each step one row below the last step it waits for. */
function rowsOf(steps: StepDef[]): StepDef[][] {
  const row = new Map<string, number>();
  const visit = (s: StepDef, path: Set<string>): number => {
    if (row.has(s.id)) return row.get(s.id)!;
    if (path.has(s.id)) return 0; // a loop, which validation reports
    path.add(s.id);
    const n = Math.max(-1, ...s.needs.map((id) => steps.find((x) => x.id === id)).map((x) => (x ? visit(x, path) : -1))) + 1;
    path.delete(s.id);
    row.set(s.id, n);
    return n;
  };
  const rows: StepDef[][] = [];
  for (const s of steps) (rows[visit(s, new Set())] ??= []).push(s);
  return rows.filter(Boolean);
}

export function Flow({ steps, selected, onSelect, status, note, bad, onInsert }: Props) {
  const ref = useRef<HTMLDivElement>(null);
  const [space, setWidth] = useState(320);
  useLayoutEffect(() => {
    const o = new ResizeObserver(([e]) => setWidth(e.contentRect.width));
    o.observe(ref.current!);
    return () => o.disconnect();
  }, []);

  const gapY = onInsert ? 46 : 26;
  const top = onInsert ? 40 : 2;

  const { nodes, width, height, lines, loops, gutter } = useMemo(() => {
    const rows = rowsOf(steps);
    const back = steps.flatMap((s) => [s.on_fail?.retry, s.revise].filter((t): t is string => !!t && steps.some((x) => x.id === t)).map((to) => ({ from: s.id, to })));
    const gutter = back.length ? 14 + Math.min(back.length, 5) * LANE : 4;
    const widest = Math.max(1, ...rows.map((r) => r.length));
    const width = Math.max(space, gutter + 2 + widest * MIN_W + (widest - 1) * GAP_X); // scrolls if need be
    const inner = width - gutter - 2;
    const nodes = new Map<string, { x: number; y: number; w: number; row: number; step: StepDef }>();
    rows.forEach((r, i) => {
      const w = (inner - GAP_X * (r.length - 1)) / r.length;
      r.forEach((step, c) => nodes.set(step.id, { x: 1 + c * (w + GAP_X), y: top + i * (H + gapY), w, row: i, step }));
    });
    const lines = steps.flatMap((s) =>
      s.needs.flatMap((n) => {
        const a = nodes.get(n);
        const b = nodes.get(s.id);
        if (!a || !b || a === b) return [];
        const [x1, y1, x2, y2] = [a.x + a.w / 2, a.y + H, b.x + b.w / 2, b.y];
        const m = y2 - gapY / 2;
        return [{ key: n + ">" + s.id, from: n, d: `M${x1} ${y1} C${x1} ${m}, ${x2} ${m}, ${x2} ${y2}` }];
      }),
    );
    const sorted = back.sort((p, q) => span(p) - span(q));
    function span(l: { from: string; to: string }) {
      return (nodes.get(l.from)?.row ?? 0) - (nodes.get(l.to)?.row ?? 0);
    }
    const loops = sorted.flatMap((l, i) => {
      const a = nodes.get(l.from)!;
      const b = nodes.get(l.to)!;
      const x = inner + 12 + (i % 5) * LANE;
      const [y1, y2] = [a.y + H / 2 - 6, b.y + H / 2 + 8];
      return [{ ...l, d: `M${a.x + a.w} ${y1} H${x - 6} Q${x} ${y1} ${x} ${y1 - 6} V${y2 + 6} Q${x} ${y2} ${x - 6} ${y2} H${b.x + b.w + 3}` }];
    });
    return { nodes, width, height: rows.length ? top + rows.length * (H + gapY) - (onInsert ? 4 : gapY) + 2 : top, lines, loops, gutter };
  }, [steps, space, gapY, top, onInsert]);

  const state = (id: string) => status?.(id);
  const entry = [...nodes.values()].filter((n) => n.row === 0);

  return (
    <div className="flow" ref={ref} style={{ height }}>
      <svg width={width} height={height} aria-hidden>
        <defs>
          <marker id="loop-arrow" viewBox="0 0 6 6" refX="5" refY="3" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M0 0 L6 3 L0 6z" />
          </marker>
        </defs>
        {onInsert && entry.map((n) => <path key={n.step.id} className="line" d={`M${n.x + n.w / 2} ${top - 8} V${top}`} />)}
        {lines.map((l) => (
          <path key={l.key} className={`line ${["succeeded", "skipped"].includes(state(l.from) ?? "") ? "passed" : ""}`} d={l.d} />
        ))}
        {loops.map((l) => (
          <path key={l.from + l.to} className={`loop ${selected === l.from || selected === l.to ? "lit" : ""}`} d={l.d} markerEnd="url(#loop-arrow)" />
        ))}
      </svg>
      {onInsert && (
        <button className="insert" style={{ left: (width - gutter) / 2, top: 18 }} {...tip("Add a step here")} aria-label="Add a step at the start" onClick={(e) => onInsert(null, e.currentTarget)}>
          <Plus size={14} />
        </button>
      )}
      {steps.map((s, i) => {
        const n = nodes.get(s.id);
        if (!n || n.step !== s) return null;
        const Icon = stepIcon[s.type] ?? stepIcon.agent;
        const st = state(s.id);
        return (
          <div key={s.id || i}>
            <button
              type="button"
              className={`node ${s.type} ${st ?? ""} ${selected === s.id ? "selected" : ""} ${bad?.has(s.id) ? "bad" : ""} ${n.w < 150 ? "narrow" : ""}`}
              style={{ left: n.x, top: n.y, width: n.w, height: H }}
              aria-pressed={selected === s.id}
              onClick={() => onSelect?.(s.id)}
              {...(onSelect && tip(onInsert ? `Edit “${s.name}”` : `Show what happened in “${s.name}”`))}
              title={onSelect ? undefined : s.name}
            >
              {st ? <StatusIcon status={st} size={17} /> : <Icon size={17} className="type-icon" />}
              <span className="node-text">
                <span className="node-name">{s.name}</span>
                <span className="node-note">{note?.(s.id) ?? stepNoun[s.type]}</span>
              </span>
            </button>
            {onInsert && (
              <button className="insert" style={{ left: n.x + n.w / 2, top: n.y + H + 22 }} {...tip("Add a step here")} aria-label={`Add a step after ${s.name}`} onClick={(e) => onInsert(s.id, e.currentTarget)}>
                <Plus size={14} />
              </button>
            )}
          </div>
        );
      })}
    </div>
  );
}
