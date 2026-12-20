import type { Config } from "./api";

type HarnessConfig = Partial<Pick<Config, "harnesses">>;

/** Harnesses offered by Settings, plus a historical name that is no longer configured. */
export function harnessNames(config: HarnessConfig, current?: string): string[] {
  return [...new Set([...(current ? [current] : []), "claude", ...Object.keys(config.harnesses ?? {})])];
}

/** Command harnesses receive a model only where their command asks for it. */
export function commandUsesModel(config: HarnessConfig, name: string): boolean {
  return name === "claude" || !!config.harnesses?.[name]?.command.some((arg) => arg.includes("{{model}}"));
}

export function modelHelp(config: HarnessConfig, name: string): string {
  if (name === "claude") return "Leave blank to use the Claude model default from Settings.";
  if (commandUsesModel(config, name)) return "Passed to the command through {{model}}. Leave blank to use its default.";
  return "This command has no {{model}} placeholder, so the model is ignored. The suggested Pi command works this way and uses Pi's own default.";
}
