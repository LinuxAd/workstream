import { describe, expect, it } from "vitest";
import { byCategory } from "./category";

const group = (...items: [string, string?][]) => byCategory(items, ([, category]) => category).map((g) => [g.category, g.items.map(([id]) => id)]);

describe("byCategory", () => {
  it("uses the fixed category order, with uncategorised last and no empty groups", () => {
    expect(group(["a"], ["b", "problem solving"], ["c", "work"], ["d", "wellness"])).toEqual([
      ["wellness", ["d"]],
      ["work", ["c"]],
      ["problem solving", ["b"]],
      [undefined, ["a"]],
    ]);
  });

  it("keeps the order of items within a group", () => {
    expect(group(["c", "work"], ["x", "gaming"], ["a", "work"], ["b", "work"])).toEqual([
      ["gaming", ["x"]],
      ["work", ["c", "a", "b"]],
    ]);
  });

  it("keeps items with an empty or invalid category, as uncategorised", () => {
    expect(group(["a", "Programming"], ["b", ""], ["c"], ["d", "other"])).toEqual([[undefined, ["a", "b", "c", "d"]]]);
  });

  it("returns nothing for no items", () => {
    expect(group()).toEqual([]);
  });
});
