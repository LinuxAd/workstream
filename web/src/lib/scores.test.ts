import { describe, expect, it } from "vitest";
import { filterScores, heldShare, scoreRows, type Score } from "./scores";

const score = (s: Partial<Score>): Score => ({ at: "2026-01-10T00:00:00Z", harness: "pi", job: "work", workflow: "W", outcome: "held", seconds: 10, ...s });

describe("scoreRows", () => {
  it("adds up each harness and requested model", () => {
    const [row] = scoreRows([
      score({ model: "a", models: ["x"], cost_usd: 1, seconds: 10, group: "g", winner: true }),
      score({ model: "a", models: ["y", "x"], cost_usd: 2, seconds: 30, outcome: "reworked", group: "g", winner: true }),
      score({ model: "a", cost_usd: 6, seconds: 20, outcome: "failed", class: "limit" }),
    ]);
    expect(row).toMatchObject({ attempts: 3, held: 1, models: ["x", "y"], failed: [["limit", 1]], medianCost: 2, costPerHeld: 9, medianSeconds: 20, wins: 1 });
  });

  it("leaves unchecked work out of the share held and its cost", () => {
    const [row, none] = scoreRows([
      score({ model: "a", cost_usd: 1 }),
      score({ model: "a", cost_usd: 1, outcome: "reworked" }),
      score({ model: "a", cost_usd: 8, outcome: "unchecked" }),
      score({ model: "b", cost_usd: 8, outcome: "unchecked" }),
    ]);
    expect(row).toMatchObject({ attempts: 3, held: 1, unchecked: 1, costPerHeld: 2 });
    expect(heldShare(row)).toBe(0.5);
    expect(heldShare(none)).toBeUndefined();
  });

  it("puts the cheapest held result first and rows with none held last", () => {
    const rows = scoreRows([
      score({ model: "none", outcome: "failed", class: "other" }),
      score({ model: "dear", cost_usd: 2 }),
      score({ model: "cheap", cost_usd: 1 }),
      score({ harness: "claude", model: "cheap", cost_usd: 3 }),
    ]);
    expect(rows.map((r) => `${r.harness} ${r.model}`)).toEqual(["pi cheap", "pi dear", "claude cheap", "pi none"]);
    expect(rows[3].costPerHeld).toBeUndefined();
  });
});

describe("filterScores", () => {
  it("filters by age, job and repo", () => {
    const all = [score({}), score({ at: "2025-01-01T00:00:00Z" }), score({ job: "decision" }), score({ repo: "app" })];
    const now = Date.parse("2026-01-11T00:00:00Z");
    expect(filterScores(all, { days: 7, job: "", repo: "" }, now)).toHaveLength(3);
    expect(filterScores(all, { days: 0, job: "", repo: "" }, now)).toHaveLength(4);
    expect(filterScores(all, { days: 0, job: "decision", repo: "" }, now)).toHaveLength(1);
    expect(filterScores(all, { days: 0, job: "", repo: "app" }, now)).toHaveLength(1);
  });
});
