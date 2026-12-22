import type { AgentChoice, AgentEvent, Attempt, Config, Run, StepDef, StepState, Workflow } from "./api";

type HarnessConfig = Partial<Pick<Config, "harnesses" | "default_harness" | "default_model">>;

export const builtins = ["claude", "pi"];

const labels: Record<string, string> = { claude: "Claude Code", pi: "Pi" };

export const harnessLabel = (name: string) => labels[name] ?? name;

/** Harnesses offered by Settings, plus a historical name that is no longer configured. */
export function harnessNames(config: HarnessConfig, current?: string): string[] {
  return [...new Set([...(current ? [current] : []), ...builtins, ...Object.keys(config.harnesses ?? {})])];
}

function hasModelPlaceholder(config: HarnessConfig, name: string): boolean {
  return !!config.harnesses?.[name]?.command.some((arg) => arg.includes("{{model}}"));
}

/** A command called "pi" in Settings replaces the built-in Pi. */
export const builtInPi = (config: HarnessConfig, name: string) => name === "pi" && !config.harnesses?.pi;

/** The agent settings a continuation starts with, matching the engine's precedence. */
export function continuationChoice(
  current: Pick<Attempt, "harness" | "model" | "rungs"> | undefined,
  state: Pick<StepState, "agent_override">,
  run: Pick<Run, "agent_override" | "launch_agent"> & { workflow: Pick<Workflow, "defaults"> },
  def: Pick<StepDef, "harness" | "model">,
): Required<AgentChoice> {
  const override = state.agent_override ?? run.agent_override ?? run.launch_agent;
  return {
    harness: current?.harness ?? override?.harness ?? def.harness ?? run.workflow.defaults.harness ?? "",
    // A ladder attempt stays on the ladder unless another model is chosen.
    model: current?.rungs
      ? ladderModel
      : current?.harness
      ? (current.model ?? "")
      : override
        ? (override.model ?? "")
        : (def.model ?? run.workflow.defaults.model ?? ""),
  };
}

/** The model asked for and those that answered, which differ when a router or a shorthand chose. `all` is set when `text` is shortened. */
export function modelSummary({ model, models = [] }: Pick<Attempt, "model" | "models">): { text: string; all?: string } {
  if (models.length === 0) return { text: model || "harness default" };
  const short = models.length > 2;
  const used = short ? `${models.slice(0, 2).join(", ")} +${models.length - 2} more` : models.join(", ");
  const all = short ? models.join(", ") : undefined;
  if (!model) return { text: used, all };
  // Pi's name for a model starts with its provider, which the reported name lacks.
  if (models.length === 1 && (model === models[0] || model.endsWith(`/${models[0]}`))) return { text: model };
  return { text: `${model} → ${used}`, all };
}

/** A handoff's earlier decisions. A failed agent decision has no message, but its model and error are worth seeing. */
export const pastDecisions = (attempts: Attempt[]) =>
  attempts.filter((a) => a.message || (a.reason === "yolo" && a.models && a.status !== "running"));

/** Claude and Pi accept a model directly; other commands need a placeholder. */
export function commandUsesModel(config: HarnessConfig, name: string): boolean {
  return name === "claude" || name === "pi" || hasModelPlaceholder(config, name);
}

/** Whether a harness keeps a step to its "read" or "edit" permissions. */
export function enforces(config: HarnessConfig, name: string, permissions: string): boolean {
  return name === "claude" || (builtInPi(config, name) && permissions === "read");
}

/** Whether an attempt recorded messages and tool calls, rather than lines of output. Pi has been both. */
export function structuredActivity(harness: string | undefined, session: boolean, events: AgentEvent[]): boolean {
  if (harness === "claude") return true;
  if (harness === "pi") return session || events.some((e) => e.kind === "tool");
  return harness === undefined && (session || !events.some((e) => e.kind === "text"));
}

/** Continues a recorded session in a terminal. Mirrors harness.TakeOver in Go. Attempts from before the harness was recorded were Claude's. */
export function takeOverCommand(harness: string | undefined, session: string): string | undefined {
  switch (harness ?? "claude") {
    case "claude": return `claude --resume ${session}`;
    case "pi": return `pi --session ${session}`;
  }
}

export interface ModelChoice {
  value: string;
  label?: string;
}

/** OpenRouter's routers. splitTier in Go reads the cost tier after the @. */
export const routers: ModelChoice[] = [
  { value: "openrouter/auto-code", label: "Picks a model each turn, tuned for coding" },
  { value: "openrouter/auto-code@low", label: "Auto Code, preferring cheaper models" },
  { value: "openrouter/auto-code@medium", label: "Auto Code, balancing cost and capability" },
  { value: "openrouter/auto-code@high", label: "Auto Code, preferring stronger models" },
  { value: "openrouter/auto", label: "Picks a model each turn, for general work" },
  { value: "openrouter/pareto-code", label: "Cheapest of the top-scoring coding models" },
  { value: "openrouter/free", label: "A random free model. No cost, variable quality" },
];

/** The model name that picks the agent from the ladder in Settings. */
export const ladderModel = "ladder";

export const suggestedLadder: Required<AgentChoice>[] = [
  { harness: "pi", model: "openrouter/free" },
  { harness: "pi", model: "openrouter/auto-code@low" },
  { harness: "pi", model: "openrouter/auto-code@medium" },
  { harness: "claude", model: "sonnet" },
];

/** Models to suggest for a harness. Only the built-in Pi is known to understand the routers. */
export function modelChoices(config: HarnessConfig & Partial<Pick<Config, "pi_models" | "ladder">>, harness: string): ModelChoice[] {
  const shorthands = ["haiku", "sonnet", "opus"];
  const ladder = config.ladder?.length ? [{ value: ladderModel, label: "Cheapest first, moving up when a step fails" }] : [];
  if (!builtInPi(config, harness)) return [...ladder, ...shorthands.map((value) => ({ value }))];
  const mapped = (m: string) => config.pi_models?.[m]?.trim();
  return [...ladder, ...shorthands.map((value) => ({ value, label: mapped(value) ? `${mapped(value)}, from Settings` : "Pi's default" })), ...routers];
}

export function modelHelp(config: HarnessConfig, name: string, workflowModel?: string): string {
  if (!commandUsesModel(config, name)) return "This command has no {{model}} placeholder, so the model is ignored.";
  const how =
    name === "claude" ? ""
    : builtInPi(config, name) ? "Choose an OpenRouter router to have a model picked for you, or name any Pi model. haiku, sonnet and opus use the Pi model set for them in Settings, or Pi's default if there is none. Any other name is passed to Pi with --model. "
    : name === "pi" && !hasModelPlaceholder(config, name) ? "Passed to Pi with --model. "
    : "Passed to the command through {{model}}. ";
  const fallback = workflowModel ? `the workflow default (${workflowModel})` : name === config.default_harness && config.default_model ? "the model default from Settings" : name === "pi" ? "Pi's own default" : "the harness default";
  return `${how}Leave blank to use ${fallback}.`;
}
