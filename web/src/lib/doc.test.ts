import { describe, expect, it } from "vitest";
import { insertAfter, insertBeside, read, remove, rename, set, setExact, setNeeds } from "./doc";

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

const step = (rest: string) => `name: X\nsteps:\n  - id: a\n    type: agent\n${rest.replace(/^/gm, "    ")}\n`;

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

  it.each([
    ["a scalar document", "hello"],
    ["a list document", "- a"],
    ["name as a list", "name: [a]\nsteps: []"],
    ["name as a map", "name: {a: b}\nsteps: []"],
    ["tags as text", "name: X\ntags: code"],
    ["a tag as a map", "name: X\ntags: [{a: b}]"],
    ["inputs as a map", "name: X\ninputs: {id: a}"],
    ["an input as text", "name: X\ninputs: [a]"],
    ["an input's id as a list", "name: X\ninputs: [{id: [a]}]"],
    ["options as text", "name: X\ninputs: [{id: a, type: select, options: b}]"],
    ["required as text", "name: X\ninputs: [{id: a, required: maybe}]"],
    ["workflow context as text", "name: X\ncontext: ~/a.md"],
    ["scaffold as a list", "name: X\nscaffold: [a]"],
    ["defaults as text", "name: X\ndefaults: opus"],
    ["defaults as a list", "name: X\ndefaults: [opus]"],
    ["a default model as a map", "name: X\ndefaults: {model: {a: b}}"],
    ["steps as text", "name: X\nsteps: build"],
    ["steps as empty text", 'name: X\nsteps: ""'],
    ["steps as a map", "name: X\nsteps: {id: a}"],
    ["a step as text", "name: X\nsteps: [build]"],
    ["a step as a list", "name: X\nsteps: [[a]]"],
    ["a step's id as a map", "name: X\nsteps: [{id: {a: b}}]"],
    ["needs as text", step("needs: b")],
    ["a need as a map", step("needs: [{id: b}]")],
    ["produces as text", step("produces: docs/plan.md")],
    ["context as text", step("context: a.md")],
    ["do_not_load as text", step("do_not_load: a.md")],
    ["show as a map", step("show: {a: b}")],
    ["fields as a map", step("fields: {id: a}")],
    ["a field as text", step("fields: [a]")],
    ["with as text", step("with: a")],
    ["with as a list", step("with: [a]")],
    ["an unquoted template", step("with: {a: {{item}}}")],
    ["on_fail as text", step("on_fail: build")],
    ["on_fail.retry as a list", step("on_fail: {retry: [a]}")],
    ["on_fail.max as text", step("on_fail: {retry: a, max: lots}")],
    ["prompt as a list", step("prompt: [a]")],
    ["check_file as a list", step("check_file: [a]")],
    ["verdict as quoted text", step('verdict: "true"')],
    ["a quoted time limit", step('timeout_minutes: "5"')],
    ["an alias without an anchor", step("needs: *b")],
    ["an unknown key with a missing anchor", "name: X\nother: *b"],
  ])("cannot draw or edit %s", (_, yaml) => {
    expect(read(yaml)).toBeNull();
    expect(set(yaml, ["name"], "Y")).toBe(yaml);
    expect(insertAfter(yaml, null, "agent").yaml).toBe(yaml);
  });

  it.each([
    ["only a name", "name: X"],
    ["blank top-level values", "name:\ndescription:\ncategory:\ntags:\ninputs:\ncontext:\nworkspace:\ndefaults:\nsteps:"],
    ["a blank step", "name: X\nsteps:\n  -"],
    ["blank list items", "name: X\ntags: [~]\ninputs:\n  -\nsteps:\n  - id: a\n    needs: [null]"],
    ["a step with no id", "name: X\nsteps: [{type: agent}]"],
    ["blank step values", step("prompt:\nneeds:\nproduces:\ncontext:\non_fail:\nwith:\nverdict:\ntimeout_minutes:")],
    ["unknown keys", "name: X\nextra: {a: [b]}\nsteps: [{id: a, wrong: [b]}]"],
    ["an empty on_fail", step("on_fail: {}")],
    ["merge keys and aliases", "name: X\nsteps:\n  - &a\n    id: a\n    produces: &p [x.md]\n  - <<: *a\n    id: b\n    produces: *p"],
  ])("draws and edits %s", (_, yaml) => {
    expect(read(yaml)).not.toBeNull();
    expect(read(set(yaml, ["name"], "Y"))!.name).toBe("Y");
    expect(read(insertAfter(yaml, null, "agent").yaml)!.steps[0].id).toBe("agent");
  });

  it("reads scalars as the parser does", () => {
    const w = read(`name: 2020-01-01\ndescription: true\ntags: [1.0, 007]\ninputs: [{id: 5, default: 1.50}]\n${step("model: 1.0\nverdict: yes\nintegrations: no\ntimeout_minutes: 1_0\nwith: {3: 4, b: }").replace("name: X\n", "")}`)!;
    expect(w).toMatchObject({ name: "2020-01-01", description: "true", tags: ["1.0", "007"], inputs: [{ id: "5", default: "1.50" }] });
    expect(w.steps[0]).toMatchObject({ model: "1.0", verdict: true, integrations: false, timeout_minutes: 10, with: { 3: "4", b: "" } });
  });

  it("fills in values left blank", () => {
    const blank = "name: X\ninputs:\ndefaults:\nsteps:\n  - id: a\n    on_fail:\n";
    expect(set(blank, ["defaults", "model"], "opus")).toBe(blank.replace("defaults:", "defaults:\n  model: opus"));
    expect(set(blank, ["defaults", "model"], "")).toBe(blank);
    expect(read(set(blank, ["steps", 0, "on_fail", "retry"], "b"))!.steps[0].on_fail).toEqual({ retry: "b" });
    expect(read(setExact(blank, ["inputs", 0], { id: "i" }))!.inputs).toEqual([{ id: "i" }]);
  });

  it("changes the right step when a blank one comes first", () => {
    const out = set("name: X\nsteps:\n  -\n  - id: a\n  - id: b\n", ["steps", 0, "run"], "ls");
    expect(read(out)!.steps.map((s) => [s.id, s.run])).toEqual([["a", "ls"], ["b", undefined]]);
  });

  it("removes a list item, and the list with its last one", () => {
    const two = "name: X\ninputs:\n  # first\n  - id: a\n    default: 5\n  - id: b\n";
    const one = set(two, ["inputs", 1], undefined);
    expect(one).toBe("name: X\ninputs:\n  # first\n  - id: a\n    default: 5\n");
    expect(set(one, ["inputs", 0], undefined)).toBe("name: X\n");
  });
});
