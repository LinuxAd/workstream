/** One finished agent attempt, as GET /api/scores returns it. */
export interface Score {
  at: string;
  harness: string;
  model?: string;
  models?: string[];
  job: string;
  workflow: string;
  repo?: string;
  outcome: "held" | "unchecked" | "reworked" | "failed";
  class?: string;
  cost_usd?: number;
  tokens?: number;
  turns?: number;
  seconds: number;
  rung?: number;
  group?: string;
  winner?: boolean;
}

/** Zero days, or an empty job or repo, means all of them. */
export interface ScoreFilter {
  days: number;
  job: string;
  repo: string;
}

export interface ScoreRow {
  harness: string;
  model: string;
  models: string[];
  attempts: number;
  held: number;
  /** Finished, but nothing went on to check the work. */
  unchecked: number;
  /** Failed attempts by class, most frequent first. */
  failed: [string, number][];
  medianCost: number;
  /** Cost of everything but unchecked work, over held results. Undefined when none held. */
  costPerHeld?: number;
  medianSeconds: number;
  /** Comparisons this model won. */
  wins: number;
}

/** Below this many attempts a row says little. */
export const fewRuns = 5;

/** Unchecked work says nothing either way, so it is left out. Undefined when that is all there is. */
export const heldShare = (r: ScoreRow) => (r.attempts > r.unchecked ? r.held / (r.attempts - r.unchecked) : undefined);

export function filterScores(scores: Score[], { days, job, repo }: ScoreFilter, now = Date.now()): Score[] {
  const since = days ? now - days * 86_400_000 : -Infinity;
  return scores.filter((s) => Date.parse(s.at) >= since && (!job || s.job === job) && (!repo || s.repo === repo));
}

function median(values: number[]): number {
  const v = [...values].sort((a, b) => a - b);
  const mid = Math.floor(v.length / 2);
  return v.length % 2 ? v[mid] : (v[mid - 1] + v[mid]) / 2;
}

/** One row for each harness and requested model, cheapest per held result first. */
export function scoreRows(scores: Score[]): ScoreRow[] {
  const groups = new Map<string, Score[]>();
  for (const s of scores) {
    const key = `${s.harness}\n${s.model ?? ""}`;
    groups.set(key, [...(groups.get(key) ?? []), s]);
  }
  const rows = [...groups.values()].map((list): ScoreRow => {
    const held = list.filter((s) => s.outcome === "held").length;
    const failed = new Map<string, number>();
    for (const s of list) if (s.outcome === "failed") failed.set(s.class ?? "other", (failed.get(s.class ?? "other") ?? 0) + 1);
    const judged = list.filter((s) => s.outcome !== "unchecked");
    const cost = judged.reduce((sum, s) => sum + (s.cost_usd ?? 0), 0);
    return {
      harness: list[0].harness,
      model: list[0].model ?? "",
      models: [...new Set(list.flatMap((s) => s.models ?? []))].sort(),
      attempts: list.length,
      held,
      unchecked: list.length - judged.length,
      failed: [...failed].sort((a, b) => b[1] - a[1]),
      medianCost: median(list.map((s) => s.cost_usd ?? 0)),
      costPerHeld: held ? cost / held : undefined,
      medianSeconds: median(list.map((s) => s.seconds)),
      wins: new Set(list.filter((s) => s.winner).map((s) => s.group)).size,
    };
  });
  return rows.sort(
    (a, b) => (a.costPerHeld ?? Infinity) - (b.costPerHeld ?? Infinity) || (heldShare(b) ?? 0) - (heldShare(a) ?? 0) || b.attempts - a.attempts,
  );
}
