import { describe, expect, it } from "vitest";
import { insertAfter, insertBeside, read, remove, rename, set, setNeeds } from "./doc";

const src = `# My workflow
name: Demo # inline
steps:
  # the plan
  - id: plan
    type: agent
    prompt: |
      Think.
      Hard.

  - id: ok
    type: handoff
    revise: plan

  - id: build
    type: agent
    prompt: "Use {{steps.plan.output}}"
    session: plan

  - id: test
    type: shell
    run: echo "$STEP_PLAN_OUTPUT"
    on_fail: { retry: build }
`;

const needs = (yaml: string) => Object.fromEntries(read(yaml)!.steps.map((s) => [s.id, s.needs]));

describe("workflow document", () => {
  it("changes one value and nothing else", () => {
    expect(set(src, ["name"], "Other")).toBe(src.replace("name: Demo", "name: Other"));
    expect(set(src, ["steps", 0, "prompt"], "Think.\nHarder.\n")).toBe(src.replace("Hard.", "Harder."));
  });

  it("writes multi-line text as a block and removes empty values", () => {
    expect(set(src, ["steps", 2, "prompt"], "One\nTwo\n")).toContain("prompt: |\n      One\n      Two\n");
    expect(set(src, ["steps", 1, "revise"], "")).not.toContain("revise");
    const nested = set(src, ["defaults", "model"], "opus");
    expect(read(nested)!.defaults.model).toBe("opus");
    expect(set(nested, ["defaults", "model"], "")).not.toContain("defaults");
  });

  it("reads, sets and clears a category without disturbing comments", () => {
    expect(read(src)!.category).toBeUndefined();
    const categorised = set(src.replace("name: Demo # inline", "name: Demo # inline\ncategory: wellness # group"), ["category"], "problem solving");
    expect(read(categorised)!.category).toBe("problem solving");
    expect(categorised).toContain("category: problem solving # group");
    expect(set(categorised, ["category"], "")).toBe(src);
  });

  it("inserts between steps without spelling out the order", () => {
    const { yaml, id } = insertAfter(src, "plan", "shell");
    expect(needs(yaml)).toEqual({ plan: [], [id]: ["plan"], ok: [id], build: ["ok"], test: ["build"] });
    expect(yaml).not.toContain("needs");
    expect(yaml).toContain("# the plan");
  });

  it("inserts at the start and into an empty workflow", () => {
    const first = insertAfter(src, null, "agent");
    expect(needs(first.yaml).plan).toEqual([first.id]);
    const tidy = insertAfter("name: X\nsteps:\n  - id: a\n    type: shell\n    run: ls\n", null, "shell").yaml;
    expect(tidy).toContain("steps:\n  - id: shell\n");
    expect(tidy).toContain("\n\n  - id: a\n");
    expect(needs(insertAfter("name: X\nsteps: []\n", null, "agent").yaml)).toEqual({ agent: [] });
  });

  it("adds a parallel step that later steps wait for", () => {
    const { yaml, id } = insertBeside(src, "build", "agent");
    expect(needs(yaml)).toEqual({ plan: [], ok: ["plan"], build: ["ok"], [id]: ["ok"], test: ["build", id] });
    expect(needs(remove(yaml, id))).toEqual(needs(src));
  });

  it("joins the gap when a step is removed", () => {
    expect(needs(remove(src, "ok"))).toEqual({ plan: [], build: ["plan"], test: ["build"] });
    expect(needs(remove(src, "plan"))).toEqual({ ok: [], build: ["ok"], test: ["build"] });
  });

  it("sets and clears an explicit order", () => {
    const two = setNeeds(src, "test", ["plan", "build"]);
    expect(two).toContain("needs: [ plan, build ]");
    expect(setNeeds(two, "test", ["build"])).toBe(src);
  });

  it("renames every mention", () => {
    const out = rename(src, "plan", "the-plan");
    for (const s of ["revise: the-plan", "session: the-plan", "steps.the-plan.output", "$STEP_THE_PLAN_OUTPUT"]) expect(out).toContain(s);
    expect(rename(src, "build", "make")).toContain("retry: make");
  });

  it("does not touch YAML it cannot read", () => {
    expect(read("a: [")).toBeNull();
    expect(set("a: [", ["name"], "x")).toBe("a: [");
  });
});
