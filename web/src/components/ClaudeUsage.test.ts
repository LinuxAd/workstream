import { describe, expect, it } from "vitest";
import { claudeUsageWindows, formatReset, hasReset, pct } from "./ClaudeUsage";

describe("ClaudeUsage helpers", () => {
  it("orders five_hour, seven_day, and extra windows", () => {
    const out = claudeUsageWindows({
      updated_at: "2026-12-22T12:00:00Z",
      status: "allowed",
      five_hour: { utilization: 0.24, resets_at: 1798000000 },
      seven_day: { utilization: 0.13, resets_at: 1798500000 },
      windows: { seven_day_opus: { utilization: 0.5 } },
    });
    expect(out.map((w) => w.key)).toEqual(["five_hour", "seven_day", "seven_day_opus"]);
    expect(out[0].label).toBe("5-hour session");
    expect(out[2].label).toBe("Weekly · opus");
  });

  it("falls back to top-level utilization", () => {
    const out = claudeUsageWindows({
      updated_at: "2026-12-22T12:00:00Z",
      rate_limit_type: "five_hour",
      utilization: 0.91,
      resets_at: 1798000000,
    });
    expect(out).toHaveLength(1);
    expect(out[0].label).toBe("5-hour session");
    expect(pct(out[0].window.utilization)).toBe(91);
  });

  it("knows when a window has started again", () => {
    const now = 1_700_000_000_000;
    expect(hasReset({ utilization: 0.9, resets_at: 1_700_000_000 - 1 }, now)).toBe(true);
    expect(hasReset({ utilization: 0.9, resets_at: 1_700_000_000 + 1 }, now)).toBe(false);
    expect(hasReset({ utilization: 0.9 }, now)).toBe(false);
  });

  it("clamps percentages and formats resets", () => {
    expect(pct(-0.1)).toBe(0);
    expect(pct(1.4)).toBe(100);
    const now = 1_700_000_000_000;
    expect(formatReset(1_700_000_000 - 10, now)).toBe("Reset passed");
    expect(formatReset(1_700_000_000 + 3600 + 1800, now)).toBe("Resets in 1h 30m");
    expect(formatReset(1_700_000_000 + 86400 * 2 + 3600 * 3, now)).toBe("Resets in 2d 3h");
  });
});
