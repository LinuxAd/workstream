import { describe, expect, it } from "vitest";
import { change, start, type, undo } from "./history";

describe("undo history", () => {
  it("takes back typing after a structural change first, then the change", () => {
    let h = change(start("a"), "a+step");
    h = type(h, "a+step x", 1000);
    h = type(h, "a+step xy", 1200);
    h = undo(h);
    expect(h.yaml).toBe("a+step");
    h = undo(h);
    expect(h.yaml).toBe("a");
    expect(h.past).toEqual([]);
    expect(undo(h)).toBe(h);
  });

  it("starts a new burst after a pause, a structural change or an undo", () => {
    let h = type(start("a"), "ab", 0);
    h = type(h, "abc", 900);
    h = type(h, "abcd", 1800);
    expect(h.past).toEqual(["a"]);
    h = type(h, "abcde", 2800);
    expect(h.past).toEqual(["a", "abcd"]);
    h = type(change(h, "S"), "S1", 2900);
    expect(h.past).toEqual(["a", "abcd", "abcde", "S"]);
    h = type(undo(h), "S2", 3000);
    expect(undo(h).yaml).toBe("S");
  });

  it("leaves nothing to undo when nothing changed", () => {
    expect(change(start("a"), "a").past).toEqual([]);
    expect(type(start("a"), "a", 0).past).toEqual([]);
    expect(type(type(start("a"), "ab", 0), "a", 100).past).toEqual([]);
  });

  it("keeps the last 30 steps", () => {
    let h = start("0");
    for (let i = 1; i <= 40; i++) h = i % 2 ? change(h, String(i)) : type(h, String(i), i * 5000);
    expect(h.past).toHaveLength(30);
    expect(h.past[0]).toBe("10");
  });
});
