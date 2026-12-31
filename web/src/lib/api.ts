export type Status = "pending" | "running" | "waiting" | "succeeded" | "failed" | "skipped" | "cancelled";
export type StepType = "agent" | "shell" | "handoff" | "foreach";

export const categories = ["wellness", "gaming", "programming", "work", "life advice", "brainstorming", "problem solving"] as const;
export type Category = (typeof categories)[number];
export const categoryLabels: Record<Category, string> = {
  wellness: "Wellness",
  gaming: "Gaming",
  programming: "Programming",
  work: "Work",
  "life advice": "Life advice",
  brainstorming: "Brainstorming",
  "problem solving": "Problem solving",
};

export interface Field {
  id: string;
  label: string;
  help?: string;
  type: "string" | "text" | "select" | "boolean" | "number";
  options?: string[];
  default?: string;
  placeholder?: string;
  required?: boolean;
}

export interface AgentSettings {
  harness?: string;
  model?: string;
  effort?: string;
  permissions?: string;
  timeout_minutes?: number;
  budget_usd?: number;
  integrations?: boolean;
  handover?: "auto" | "none";
  /** Most estimated tokens a step may start with. */
  context_budget?: number;
  budget_action?: "warn" | "fail";
}

export interface StepDef extends AgentSettings {
  id: string;
  name: string;
  type: StepType;
  needs: string[];
  when?: string;
  prompt?: string;
  session?: string;
  produces?: string[];
  verdict?: boolean;
  context?: string[] | null;
  do_not_load?: string[];
  run?: string;
  on_fail?: { retry: string; max?: number };
  message?: string;
  show?: string[] | null;
  fields?: Field[];
  revise?: string;
  items?: string;
  workflow?: string;
  with?: Record<string, string>;
  title?: string;
  parallel?: boolean;
}

export interface Workflow {
  name: string;
  description: string;
  category?: Category;
  tags: string[] | null;
  inputs: Field[] | null;
  context?: string[] | null;
  workspace: "new" | "repo" | "scratch";
  defaults: AgentSettings;
  steps: StepDef[];
}

export interface Issue {
  step?: string;
  message: string;
}

export interface Entry {
  id: string;
  source: string;
  workflow: Workflow | null;
  issues: Issue[];
}

export interface Detail extends Entry {
  yaml: string;
  path: string;
}

export interface SourceStatus {
  name: string;
  url?: string;
  path?: string;
  dir: string;
  error?: string;
  git: boolean;
  remote?: string;
  branch?: string;
  ahead: number;
  behind: number;
  changed: string[];
  workflows: number;
}

/** One part of what an attempt was sent. Tokens are estimates. */
export interface ContextSource {
  kind: string;
  label: string;
  bytes: number;
  tokens: number;
}

/** What an attempt was sent, and the files its agent went on to read. */
export interface ContextManifest {
  sources: ContextSource[];
  total_bytes: number;
  total_tokens: number;
  /** Leaves out what it was told about earlier attempts. The budget limits this. */
  counted_tokens: number;
  budget_tokens?: number;
  over_budget?: boolean;
  declared_read?: string[];
  do_not_load?: string[];
  actual_read?: string[];
  out_of_scope?: string[];
  forbidden_hit?: string[];
}

export interface Attempt {
  reason: string;
  harness?: string;
  model?: string;
  models?: string[];
  /** Position (from 1) and length of the model ladder, on attempts made on it. */
  rung?: number;
  rungs?: number;
  message?: string;
  prompt?: string;
  context?: ContextManifest;
  status: Status;
  output?: string;
  error?: string;
  session_id?: string;
  cost_usd?: number;
  turns?: number;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_creation_tokens?: number;
  denials?: string[];
  started_at: string;
  finished_at?: string;
}

export interface ChildRun {
  index: number;
  item: string;
  run_id?: string;
  title?: string;
  status: Status;
  error?: string;
}

export interface AgentChoice {
  harness: string;
  model?: string;
}

export interface StepState {
  status: Status;
  agent_override?: AgentChoice;
  decided_by?: "person" | "agent";
  output?: string;
  error?: string;
  question?: string;
  fields?: Record<string, string>;
  children?: ChildRun[];
  loops?: number;
  attempts: Attempt[];
}

export interface Run {
  id: string;
  title: string;
  workflow_id: string;
  workflow: Workflow;
  inputs: Record<string, string>;
  workspace: { type: string; path: string; repo?: string; branch?: string };
  status: Status;
  created_at: string;
  finished_at?: string;
  steps: Record<string, StepState>;
  parent_run_id?: string;
  yolo?: boolean;
  pinned?: boolean;
  launch_agent?: AgentChoice;
  agent_override?: AgentChoice;
  group?: string;
  winner?: boolean;
  /** How many changes people asked for. */
  requests: number;
  review?: Review;
}

/** An edit to the workflow or its context files that would save asking for the same change again. */
export interface Suggestion {
  id: string;
  title: string;
  reason: string;
  quote: string;
  changes: Change[];
  state?: "applied" | "dismissed";
}

export interface Review {
  status: "running" | "succeeded" | "failed";
  error?: string;
  harness: string;
  model?: string;
  cost_usd?: number;
  suggestions: Suggestion[];
}

export interface RunSummary {
  id: string;
  title: string;
  workflow: string;
  workflow_id: string;
  category?: Category;
  project: string;
  status: Status;
  created_at: string;
  updated_at: string;
  finished_at?: string;
  cost_usd: number;
  budget_usd?: number;
  parent_run_id?: string;
  group?: string;
  winner?: boolean;
  pinned?: boolean;
  /** Suggested improvements that nobody has decided on. */
  suggestions?: number;
  steps: {
    id: string;
    name: string;
    type: StepType;
    status: Status;
    asking?: boolean;
    error?: string;
    harness?: string;
    model?: string;
    models?: string[];
  }[];
}

export interface AgentEvent {
  seq: number;
  at: string;
  kind: "text" | "tool" | "tool_result" | "notice" | "error";
  text?: string;
  tool?: string;
  call_id?: string;
  detail?: string;
  failed?: boolean;
}

export interface Update {
  run_id: string;
  run?: RunSummary;
  deleted?: boolean;
  step?: string;
  attempt: number;
  event?: AgentEvent;
}

export interface Change {
  path: string;
  status: "added" | "modified" | "deleted";
  added: number;
  deleted: number;
  binary?: boolean;
  diff: string;
}

export interface Config {
  projects_dir: string;
  editor: string;
  terminal: "system" | "herdr";
  default_harness: string;
  default_model: string;
  decision_harness: string;
  decision_model: string;
  /** What the model "ladder" means: agents to try, cheapest first. */
  ladder: Required<AgentChoice>[] | null;
  max_parallel: number;
  max_parallel_free: number;
  run_budget_usd: number;
  notifications: boolean;
  claude_hooks: boolean;
  telemetry: boolean;
  pi_models: Record<string, string> | null;
  free_models: string[] | null;
  harnesses: Record<string, { command: string[] }> | null;
}

export interface Telemetry {
  version: number;
  starts: Record<string, number>;
  counts: Record<string, number>;
}

export interface ClaudeLimitWindow {
  utilization: number;
  resets_at?: number;
}

export interface ClaudeUsage {
  updated_at: string;
  status?: string;
  rate_limit_type?: string;
  utilization?: number;
  resets_at?: number;
  overage_status?: string;
  overage_resets_at?: number;
  is_using_overage?: boolean;
  five_hour?: ClaudeLimitWindow;
  seven_day?: ClaudeLimitWindow;
  windows?: Record<string, ClaudeLimitWindow>;
}

export interface ClaudeUsageResponse {
  installed: boolean;
  usage: ClaudeUsage | null;
}

export interface HarnessPlugin {
  name: string;
  label?: string;
  kind?: string;
  bin?: string;
  missing?: string;
  command?: string[];
  take_over?: string[];
  resumes?: boolean;
  permissions?: string;
  shorthands?: string[];
  models?: { value: string; label?: string }[];
  efforts?: string[];
  supports_free?: boolean;
  builtin: boolean;
  source?: string;
}

export interface Settings {
  config: Config;
  home: string;
  found: Record<string, boolean>;
  plugins?: HarnessPlugin[];
  herdr: boolean;
  projects_path: string;
}

/** The workflow id of runs that change Workstream itself. That workflow is built in, so it has no page in the library. */
export const improveID = "improve";

/** The workflow id of the runs of a comparison. Also built in. */
export const compareID = "compare";

export interface Contender {
  run: string;
  harness: string;
  model?: string;
  models?: string[];
  status: Status;
  /** Null when there was no check, or it has not run. */
  passed: boolean | null;
  cost_usd: number;
  tokens: number;
  turns: number;
  seconds: number;
  /** Null when the changes could not be read. */
  files: number | null;
  added: number;
  deleted: number;
  error?: string;
  winner: boolean;
  kept_commit?: string;
}

export interface Comparison {
  id: string;
  task: string;
  check: string;
  repo: string;
  contenders: Contender[];
}

export interface ComparisonSummary {
  id: string;
  task: string;
  repo: string;
  created_at: string;
  winner?: string;
}

async function call<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  let res: Response;
  try {
    res = await fetch("/api" + path, {
      method,
      headers: body === undefined ? undefined : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal,
    });
  } catch {
    throw new Error("Workstream is not responding. Check that it is still running in your terminal.");
  }
  const data = await res.json().catch(() => ({ error: `Unexpected response (${res.status})` }));
  if (!res.ok) throw new Error(data.error);
  return data as T;
}

export const get = <T>(path: string) => call<T>("GET", path);
export const post = <T = unknown>(path: string, body: unknown = {}, signal?: AbortSignal) => call<T>("POST", path, body, signal);
export const put = <T = unknown>(path: string, body: unknown) => call<T>("PUT", path, body);
export const del = (path: string) => call("DELETE", path);

/** Has a workflow written or changed by an agent. Resolves to null if aborted, even if a reply or failure still arrives. */
export async function draft(body: { request: string; current?: string } & Partial<AgentChoice>, signal: AbortSignal): Promise<string | null> {
  try {
    const { yaml } = await post<{ yaml: string }>("/draft", body, signal);
    return signal.aborted ? null : yaml;
  } catch (e) {
    if (signal.aborted) return null;
    throw e;
  }
}

export const filePath = (run: string, path: string) => `/runs/${run}/file?path=${encodeURIComponent(path)}`;
