import { describe, expect, it } from "vitest";
import type { Config } from "./api";
import { commandUsesModel, harnessNames, modelHelp } from "./harness";

const config: Config = {
  projects_dir: "~/projects",
  editor: "code",
  terminal: "system",
  default_harness: "claude",
  default_model: "sonnet",
  max_parallel: 4,
  notifications: false,
  claude_hooks: false,
  telemetry: false,
  harnesses: {
    pi: { command: ["pi", "-p"] },
    other: { command: ["agent", "--model", "{{model}}", "{{prompt}}"] },
  },
};

describe("continuation harness choices", () => {
  it("uses Settings availability and retains a historical harness", () => {
    expect(harnessNames(config, "old")).toEqual(["old", "claude", "pi", "other"]);
    expect(harnessNames(config)).toEqual(["claude", "pi", "other"]);
  });

  it("passes models to Claude, Pi, and commands with a placeholder", () => {
    expect(commandUsesModel(config, "claude")).toBe(true);
    expect(commandUsesModel(config, "other")).toBe(true);
    expect(commandUsesModel(config, "pi")).toBe(true);
    expect(modelHelp(config, "pi")).toContain("--model");
    expect(modelHelp(config, "pi")).toContain("Pi's own default");
    expect(modelHelp(config, "other")).toContain("{{model}}");
  });

  it("describes workflow and Settings defaults for the selected harness", () => {
    expect(modelHelp(config, "pi", "sonnet")).toContain("workflow default (sonnet)");
    expect(modelHelp({ ...config, default_harness: "pi" }, "pi")).toContain("default from Settings");
    expect(modelHelp({ ...config, default_harness: "pi" }, "claude")).toContain("harness default");
  });

  it("keeps a custom Pi placeholder configuration", () => {
    const custom = { harnesses: { pi: { command: ["pi", "--model", "{{model}}", "-p"] } } };
    expect(commandUsesModel(custom, "pi")).toBe(true);
    expect(modelHelp(custom, "pi")).toContain("{{model}}");
  });
});
