// Undo for the workflow builder. A burst of typing is one step.

export interface History {
  yaml: string;
  past: string[];
  /** When the latest step was last typed in. Null once it cannot grow. */
  typed: number | null;
}

const limit = 30;
const pause = 1000;

export const start = (yaml: string): History => ({ yaml, past: [], typed: null });

export function change(h: History, yaml: string): History {
  return yaml === h.yaml ? h : { yaml, past: [...h.past, h.yaml].slice(-limit), typed: null };
}

export function type(h: History, yaml: string, now: number): History {
  if (yaml === h.yaml) return h;
  if (h.typed === null || now - h.typed >= pause) return { ...change(h, yaml), typed: now };
  if (yaml === h.past.at(-1)) return undo(h);
  return { ...h, yaml, typed: now };
}

export function undo(h: History): History {
  return h.past.length ? { yaml: h.past.at(-1)!, past: h.past.slice(0, -1), typed: null } : h;
}
