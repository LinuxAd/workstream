import { describe, expect, it } from "vitest";
import type { AgentEvent, Config, HarnessPlugin } from "./api";
import { commandUsesModel, continuationChoice, effortChoices, enforces, harnessLabel, harnessNames, modelChoices, modelHelp, modelSummary, pastDecisions, routers, structuredActivity, takeOverCommand } from "./harness";

const config: Config = {
  projects_dir: "~/projects",
  editor: "code",
  terminal: "system",
  default_harness: "claude",
  default_model: "sonnet",
  decision_harness: "",
  decision_model: "",
  ladder: null,
  max_parallel: 4,
  max_parallel_free: 2,
  run_budget_usd: 0,
  notifications: false,
  claude_hooks: false,
  telemetry: false,
  pi_models: { opus: "openrouter/x" },
  free_models: null,
  harnesses: {
    other: { command: ["agent", "--model", "{{model}}", "{{prompt}}"] },
  },
};

describe("continuation agent choices", () => {
  const defaults = { harness: "claude", model: "sonnet" };
  const pinned = { harness: "claude", model: "opus" };

  it("does not resurrect a pinned model when the attempt used its harness default", () => {
    expect(continuationChoice(
      { harness: "codex" },
      {},
      { launch_agent: { harness: "codex" }, workflow: { defaults } },
      pinned,
    )).toEqual({ harness: "codex", model: "" });
  });

  it("uses the launch pair on a cancelled step with no attempts", () => {
    expect(continuationChoice(
      undefined,
      {},
      { launch_agent: { harness: "codex", model: "o3" }, workflow: { defaults } },
      pinned,
    )).toEqual({ harness: "codex", model: "o3" });
  });

  it("gives step and run continuation overrides precedence over the launch pair", () => {
    const run = {
      agent_override: { harness: "other", model: "run-model" },
      launch_agent: { harness: "codex", model: "launch-model" },
      workflow: { defaults },
    };
    expect(continuationChoice(undefined, {}, run, pinned)).toEqual({ harness: "other", model: "run-model" });
    expect(continuationChoice(undefined, { agent_override: { harness: "pi" } }, run, pinned)).toEqual({ harness: "pi", model: "" });
  });

  it("uses workflow settings only without an attempt or override", () => {
    expect(continuationChoice(undefined, {}, { workflow: { defaults } }, pinned)).toEqual(pinned);
    expect(continuationChoice(undefined, {}, { workflow: { defaults } }, {})).toEqual(defaults);
  });
});

describe("continuation harness choices", () => {
  it("uses Settings availability and retains a historical harness", () => {
    expect(harnessNames(config, "old")).toEqual(["old", "claude", "pi", "other"]);
    expect(harnessNames(config)).toEqual(["claude", "pi", "other"]);
  });

  it("passes models to Claude, Pi, and commands with a placeholder", () => {
    expect(commandUsesModel(config, "claude")).toBe(true);
    expect(commandUsesModel(config, "other")).toBe(true);
    expect(commandUsesModel(config, "pi")).toBe(true);
    expect(modelHelp(config, "pi")).toContain("OpenRouter router");
    expect(modelHelp(config, "pi")).toContain("set for them in Settings");
    expect(modelHelp(config, "pi")).toContain("--model");
    expect(modelHelp(config, "pi")).toContain("Pi's own default");
    expect(modelHelp(config, "other")).toContain("{{model}}");
  });

  it("describes workflow and Settings defaults for the selected harness", () => {
    expect(modelHelp(config, "pi", "sonnet")).toContain("workflow default (sonnet)");
    expect(modelHelp({ ...config, default_harness: "pi" }, "pi")).toContain("default from Settings");
    expect(modelHelp({ ...config, default_harness: "pi" }, "claude")).toContain("harness default");
  });

  it("keeps a custom Pi command, listed once", () => {
    const custom = { harnesses: { pi: { command: ["pi", "-p", "--thinking", "high"] } } };
    expect(harnessNames(custom)).toEqual(["claude", "pi"]);
    expect(commandUsesModel(custom, "pi")).toBe(true);
    expect(modelHelp(custom, "pi")).toContain("Passed to Pi with --model");
    expect(modelHelp(custom, "pi")).not.toContain("Settings");
  });

  it("keeps a custom Pi placeholder configuration", () => {
    const custom = { harnesses: { pi: { command: ["pi", "--model", "{{model}}", "-p"] } } };
    expect(commandUsesModel(custom, "pi")).toBe(true);
    expect(modelHelp(custom, "pi")).toContain("{{model}}");
  });
});

it("labels the built-in harnesses", () => {
  expect(["claude", "pi", "codex"].map((h) => harnessLabel(h))).toEqual(["Claude Code", "Pi", "codex"]);
});

it("knows which permissions each harness enforces", () => {
  const custom = { harnesses: { pi: { command: ["pi", "-p", "-x"] } } };
  expect(["read", "edit"].map((p) => enforces(config, "claude", p))).toEqual([true, true]);
  expect(["read", "edit"].map((p) => enforces(config, "pi", p))).toEqual([true, false]);
  expect(["read", "edit"].map((p) => enforces(custom, "pi", p))).toEqual([false, false]);
  expect(["read", "edit"].map((p) => enforces(config, "other", p))).toEqual([false, false]);
});

it("shows structured activity only where the harness recorded it", () => {
  const event = (kind: AgentEvent["kind"]): AgentEvent => ({ seq: 1, at: "", kind, text: "x" });
  const text = [event("text")];
  expect(structuredActivity("claude", false, text)).toBe(true);
  expect(structuredActivity("pi", true, text)).toBe(true);
  expect(structuredActivity("pi", false, [event("tool")])).toBe(true);
  expect(structuredActivity("pi", false, text)).toBe(false); // an old plain-text attempt
  expect(structuredActivity("codex", false, text)).toBe(false);
  // Attempts from before the harness was recorded.
  expect(structuredActivity(undefined, true, text)).toBe(true);
  expect(structuredActivity(undefined, false, text)).toBe(false);
});

it("builds the commands that take over a session", () => {
  expect(takeOverCommand("claude", "s1")).toBe("claude --resume s1");
  expect(takeOverCommand("pi", "s1")).toBe("pi --session s1");
  expect(takeOverCommand(undefined, "s1")).toBe("claude --resume s1"); // from before the harness was recorded
  expect(takeOverCommand("codex", "s1")).toBeUndefined();
});

describe("modelSummary", () => {
  const text = (model?: string, models?: string[]) => modelSummary({ model, models }).text;

  it("shows what was asked for and what answered", () => {
    expect(text("openrouter/auto-code", ["a/one", "b/two"])).toBe("openrouter/auto-code → a/one, b/two");
    expect(text("opus", ["a/one"])).toBe("opus → a/one");
  });

  it("shows a model once when it is the one asked for", () => {
    expect(text("a/one", ["a/one"])).toBe("a/one");
    expect(text("openrouter/a/one", ["a/one"])).toBe("openrouter/a/one");
  });

  it("shows the reported model when none was asked for", () => {
    expect(text(undefined, ["a/one"])).toBe("a/one");
  });

  it("falls back to what was asked for", () => {
    expect(text("opus")).toBe("opus");
    expect(text()).toBe("harness default");
  });

  it("shortens a long list and keeps the whole one", () => {
    expect(modelSummary({ model: "openrouter/free", models: ["a", "b"] }).all).toBeUndefined();
    expect(modelSummary({ model: "openrouter/free", models: ["a", "b", "c", "d"] })).toEqual({ text: "openrouter/free → a, b +2 more", all: "a, b, c, d" });
  });
});

describe("modelChoices", () => {
  const values = (name: string, c = config) => modelChoices(c, name).map((m) => m.value);

  it("suggests routers only for the built-in Pi", () => {
    const shorthands = ["haiku", "sonnet", "opus"];
    expect(values("claude")).toEqual(shorthands);
    expect(values("other")).toEqual(shorthands);
    expect(values("pi")).toEqual([...shorthands, ...routers.map((r) => r.value)]);
    expect(values("pi", { ...config, harnesses: { pi: { command: ["pi", "-p"] } } })).toEqual(shorthands);
  });

  it("shows what a shorthand means on Pi", () => {
    const label = (v: string) => modelChoices(config, "pi").find((m) => m.value === v)?.label;
    expect(label("opus")).toBe("openrouter/x, from Settings");
    expect(label("haiku")).toBe("Pi's default");
  });
});

describe("pastDecisions", () => {
  const attempt = { status: "failed", started_at: "" } as const;

  it("keeps a failed agent decision, so its model can be seen", () => {
    const failed = { ...attempt, reason: "yolo", models: ["a/one"], error: "invalid decision JSON" };
    expect(pastDecisions([failed])).toEqual([failed]);
  });

  it("leaves out a decision still being made, and attempts with nothing to show", () => {
    expect(pastDecisions([{ ...attempt, status: "running", reason: "yolo", models: ["a/one"] }, { ...attempt, reason: "approved" }])).toEqual([]);
  });
});

describe("model ladder", () => {
  const ladder = [{ harness: "claude", model: "sonnet" }];

  it("is offered for any harness only once it has rungs", () => {
    expect(modelChoices(config, "claude").map((c) => c.value)).not.toContain("ladder");
    for (const harness of ["claude", "pi", "other"]) {
      expect(modelChoices({ ...config, ladder }, harness)[0].value).toBe("ladder");
    }
  });

  it("says that the chosen harness is not used, and where the ladder starts", () => {
    const free = [{ harness: "pi", model: "openrouter/free" }, ...ladder];
    const note = modelChoices({ ...config, ladder: free }, "claude")[0].note;
    expect(note).toContain("not the one chosen here");
    expect(note).toContain("Pi (openrouter/free)");
  });

  it("is kept when continuing a ladder attempt", () => {
    expect(continuationChoice({ harness: "pi", model: "openrouter/free", rungs: 2 }, {}, { workflow: { defaults: {} } }, {}))
      .toEqual({ harness: "pi", model: "ladder" });
  });
});

describe("plugin metadata", () => {
  const plugins: HarnessPlugin[] = [
    { name: "claude", label: "Claude Code", kind: "claude", permissions: "all", efforts: ["low", "high"], shorthands: ["haiku", "opus"], take_over: ["claude", "--resume", "{{session}}"], builtin: true, source: "builtin" },
    { name: "aider", label: "Aider CLI", kind: "command", command: ["aider", "--model", "{{model}}", "{{prompt}}"], permissions: "read", efforts: ["low", "medium"], models: [{ value: "sonnet", label: "Fast" }], take_over: ["aider", "--session", "{{session}}"], builtin: false, source: "user" },
  ];

  it("drives names, labels, models, efforts, permissions, and take-over commands", () => {
    expect(harnessNames(config, undefined, plugins)).toEqual(["claude", "aider", "other"]);
    expect(harnessLabel("aider", plugins)).toBe("Aider CLI");
    expect(effortChoices("claude", plugins)).toEqual(["low", "high"]);
    expect(effortChoices("aider", plugins)).toEqual(["low", "medium"]);
    expect(modelChoices(config, "aider", plugins)).toEqual([{ value: "sonnet", label: "Fast" }]);
    expect(enforces(config, "aider", "read", plugins)).toBe(true);
    expect(enforces(config, "aider", "edit", plugins)).toBe(false);
    expect(takeOverCommand("aider", "sess-1", plugins)).toBe("aider --session sess-1");
  });
});
