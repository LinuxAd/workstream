import type { Config } from "./api";

type HarnessConfig = Partial<Pick<Config, "harnesses" | "default_harness" | "default_model">>;

/** Harnesses offered by Settings, plus a historical name that is no longer configured. */
export function harnessNames(config: HarnessConfig, current?: string): string[] {
  return [...new Set([...(current ? [current] : []), "claude", ...Object.keys(config.harnesses ?? {})])];
}

function hasModelPlaceholder(config: HarnessConfig, name: string): boolean {
  return !!config.harnesses?.[name]?.command.some((arg) => arg.includes("{{model}}"));
}

/** Claude and Pi accept a model directly; other commands need a placeholder. */
export function commandUsesModel(config: HarnessConfig, name: string): boolean {
  return name === "claude" || name === "pi" || hasModelPlaceholder(config, name);
}

export function modelHelp(config: HarnessConfig, name: string, workflowModel?: string): string {
  if (!commandUsesModel(config, name)) return "This command has no {{model}} placeholder, so the model is ignored.";
  const how = name === "claude" ? "" : name === "pi" && !hasModelPlaceholder(config, name) ? "Passed to Pi with --model. " : "Passed to the command through {{model}}. ";
  const fallback = workflowModel ? `the workflow default (${workflowModel})` : name === config.default_harness && config.default_model ? "the model default from Settings" : name === "pi" ? "Pi's own default" : "the harness default";
  return `${how}Leave blank to use ${fallback}.`;
}
