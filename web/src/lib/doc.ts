// Edits a workflow's YAML through its syntax tree, so comments, ordering and
// formatting survive changes made in the visual builder.
import { type Document, isAlias, isCollection, isMap, isScalar, isSeq, parseDocument, type Scalar, visit, type YAMLMap, type YAMLSeq } from "yaml";
import type { StepDef, StepType, Workflow } from "./api";

export type Path = (string | number)[];

const print = (doc: Document) => doc.toString({ lineWidth: 0 });

type Shape = "text" | "number" | "flag" | "texts" | [Shape] | { [key: string]: Shape };

// What the parser in internal/workflow/workflow.go accepts for each setting.
const settings: Shape = { harness: "text", model: "text", effort: "text", permissions: "text", timeout_minutes: "number", budget_usd: "number", integrations: "flag", handover: "text", context_budget: "number", budget_action: "text" };
const field: Shape = { id: "text", label: "text", help: "text", type: "text", options: ["text"], default: "text", placeholder: "text", required: "flag" };
const step: Shape = {
  ...settings,
  id: "text",
  name: "text",
  type: "text",
  needs: ["text"],
  when: "text",
  prompt: "text",
  contract: "text",
  session: "text",
  produces: ["text"],
  verdict: "flag",
  check_file: "text",
  context: ["text"],
  do_not_load: ["text"],
  run: "text",
  on_fail: { retry: "text", max: "number" },
  message: "text",
  show: ["text"],
  fields: [field],
  revise: "text",
  items: "text",
  workflow: "text",
  with: "texts",
  title: "text",
  parallel: "flag",
};
const workflow: Shape = { name: "text", description: "text", category: "text", tags: ["text"], inputs: [field], workspace: "text", defaults: settings, context: ["text"], scaffold: "text", steps: [step] };

const isNull = (node: unknown) => node == null || (isScalar(node) && node.value === null);
/** A value as written, so that 1.0 stays 1.0. */
const text = (node: Scalar) => (typeof node.value === "string" ? node.value : (node.source ?? String(node.value)));

/** Converts a document the way the parser does. Blank values are left out. Returns null if any value is the wrong kind. */
function decode(doc: Document): unknown {
  let ok = true;
  const wrong = () => void (ok = false);
  visit(doc, { Alias: (_, node) => (node.resolve(doc) ? undefined : wrong()) });

  const at = (raw: unknown, shape: Shape): unknown => {
    const node = isAlias(raw) ? raw.resolve(doc) : raw;
    if (isNull(node)) return undefined;
    if (Array.isArray(shape)) return isSeq(node) ? node.items.map((n) => at(n, shape[0])).filter((v) => v !== undefined) : wrong();
    if (typeof shape === "object" || shape === "texts") {
      if (!isMap(node)) return wrong();
      const entries = node.items.flatMap(({ key, value }): [string, unknown][] => {
        const k = isScalar(key) ? text(key) : "";
        if (shape === "texts") return [[k, at(value, "text") ?? ""]];
        const v = Object.hasOwn(shape, k) ? at(value, shape[k]) : undefined;
        return v === undefined ? [] : [[k, v]];
      });
      return Object.fromEntries(entries);
    }
    if (!isScalar(node)) return wrong();
    if (shape === "text") return text(node);
    const v = node.value;
    if (shape === "flag") {
      if (typeof v === "boolean") return v;
      if (/^(y|Y|yes|Yes|YES|on|On|ON)$/.test(String(v))) return true;
      return /^(n|N|no|No|NO|off|Off|OFF)$/.test(String(v)) ? false : wrong();
    }
    if (typeof v === "number") return v;
    // The parser also takes 1_000 and 0b11.
    const n = node.type === "PLAIN" && /^[-+]?\.?\d/.test(String(v)) ? Number(String(v).replaceAll("_", "")) : NaN;
    return Number.isNaN(n) ? wrong() : n;
  };
  const value = at(doc.contents, workflow);
  return ok ? value : null;
}

function open(yaml: string) {
  const doc = parseDocument(yaml);
  const value = doc.errors.length ? null : (decode(doc) as Partial<Workflow> | null | undefined);
  return value ? { doc, value } : null;
}

/** Reads YAML leniently for display. Returns null if it cannot be drawn. */
export function read(yaml: string): Workflow | null {
  const w = open(yaml)?.value;
  if (!w) return null;
  const steps = w.steps ?? [];
  steps.forEach((s, i) => {
    s.id ??= "";
    s.name = s.name || humanise(s.id) || `Step ${i + 1}`;
    s.needs ??= i > 0 ? [steps[i - 1].id] : [];
  });
  return {
    name: w.name ?? "",
    description: w.description ?? "",
    category: w.category || undefined,
    tags: w.tags ?? [],
    inputs: w.inputs ?? [],
    workspace: w.workspace || "scratch",
    defaults: w.defaults ?? {},
    steps,
  };
}

export const humanise = (id: string) => {
  const s = id.replace(/[-_]/g, " ");
  return s.charAt(0).toUpperCase() + s.slice(1);
};

function edit(yaml: string, fn: (doc: Document) => void): string {
  const doc = open(yaml)?.doc;
  if (!doc) return yaml;
  // The parser skips blank entries, so without them a position here is the same as in what was read.
  const compact = (seq: unknown) => isSeq(seq) && (seq.items = seq.items.filter((n) => !isNull(n)));
  compact(doc.get("inputs"));
  const steps = doc.get("steps");
  compact(steps);
  if (isSeq(steps)) steps.items.forEach((s) => isMap(s) && compact(s.get("fields")));
  fn(doc);
  return print(doc);
}

const empty = (v: unknown) => v === undefined || v === "" || v === false || (Array.isArray(v) && v.length === 0);

/** Sets a value. Empty values remove the key, and any parent left empty by that. */
export function set(yaml: string, path: Path, value: unknown): string {
  return edit(yaml, (doc) => {
    if (!empty(value)) {
      put(doc, path, value);
      return;
    }
    if (!doc.hasIn(path)) return;
    doc.deleteIn(path);
    const parent = path.slice(0, -1);
    if (parent.length && typeof parent.at(-1) === "string") {
      const node = doc.getIn(parent);
      if (isCollection(node) && node.items.length === 0) doc.deleteIn(parent);
    }
  });
}

/** Sets a value that must be kept even when empty, such as needs: []. */
export const setExact = (yaml: string, path: Path, value: unknown) => edit(yaml, (doc) => put(doc, path, value));

function put(doc: Document, path: Path, value: unknown) {
  const old = doc.getIn(path, true);
  if (isScalar(old) && (typeof value !== "object" || value === null)) {
    // Keeps the comment and block style of the existing value.
    if (typeof value === "string" && value.includes("\n") && old.type !== "BLOCK_LITERAL") old.type = "BLOCK_LITERAL";
    old.value = value;
    return;
  }
  path.slice(1).forEach((key, i) => {
    const parent = path.slice(0, i + 1);
    if (doc.hasIn(parent) && isNull(doc.getIn(parent, true))) doc.setIn(parent, doc.createNode(typeof key === "number" ? [] : {}));
  });
  const node = doc.createNode(value);
  if (isSeq(node) && node.items.every(isScalar)) node.flow = true;
  doc.setIn(path, node);
}

const stepsOf = (doc: Document) => {
  let seq = doc.get("steps");
  if (!isSeq(seq)) {
    doc.set("steps", doc.createNode([]));
    seq = doc.get("steps");
  }
  return seq as YAMLSeq<YAMLMap>;
};

const idOf = (m: YAMLMap) => {
  const id = m.get("id", true);
  return isScalar(id) && !isNull(id) ? text(id) : "";
};

/** The steps each step follows, with the "step above" default made explicit. */
function needsOf(seq: YAMLSeq<YAMLMap>): Map<string, string[]> {
  const out = new Map<string, string[]>();
  seq.items.forEach((m, i) => {
    const n = m.get("needs");
    out.set(idOf(m), isSeq(n) ? n.items.filter((v) => isScalar(v) && !isNull(v)).map((v) => text(v as Scalar)) : i > 0 ? [idOf(seq.items[i - 1])] : []);
  });
  return out;
}

/** Writes the wanted order back, leaving needs out wherever the default says the same. */
function writeNeeds(doc: Document, seq: YAMLSeq<YAMLMap>, wanted: Map<string, string[]>) {
  const now = needsOf(seq);
  seq.items.forEach((m, i) => {
    const id = idOf(m);
    const want = [...new Set(wanted.get(id) ?? [])];
    if (same(now.get(id) ?? [], want)) return;
    if (same(want, i > 0 ? [idOf(seq.items[i - 1])] : [])) {
      m.delete("needs");
      return;
    }
    const node = doc.createNode(want) as YAMLSeq;
    node.flow = true;
    m.set("needs", node);
  });
}

const same = (a: string[], b: string[]) => a.length === b.length && a.every((x) => b.includes(x));

type Spaced = { spaceBefore?: boolean };

const blank: Record<StepType, Record<string, unknown>> = {
  agent: { prompt: "Describe what the agent should do.\n" },
  shell: { run: "echo \"replace me\"\n" },
  handoff: { message: "What should be checked or decided here?\n" },
  foreach: { items: "", workflow: "" },
};

function newStep(doc: Document, seq: YAMLSeq<YAMLMap>, type: StepType): { id: string; node: YAMLMap } {
  const taken = new Set(seq.items.map(idOf));
  let id: string = type;
  for (let n = 2; taken.has(id); n++) id = `${type}-${n}`;
  const node = doc.createNode({ id, name: { agent: "New agent step", shell: "New command", handoff: "New handoff", foreach: "Run for each item" }[type], type, ...blank[type] }) as YAMLMap;
  if (seq.items.length) (node as Spaced).spaceBefore = true;
  return { id, node };
}

/** Inserts a step after another, taking over the steps that followed it. With no `after`, it goes first. */
export function insertAfter(yaml: string, after: string | null, type: StepType): { yaml: string; id: string } {
  let id = "";
  const out = edit(yaml, (doc) => {
    const seq = stepsOf(doc);
    seq.flow = false;
    const needs = needsOf(seq);
    const step = newStep(doc, seq, type);
    id = step.id;
    for (const [k, v] of needs) {
      if (after ? v.includes(after) : v.length === 0) needs.set(k, after ? v.map((n) => (n === after ? id : n)) : [id]);
    }
    needs.set(id, after ? [after] : []);
    const at = after ? seq.items.findIndex((m) => idOf(m) === after) + 1 : 0;
    if (at === 0 && seq.items.length) {
      // The blank line belongs between the steps, not above the first.
      (step.node as Spaced).spaceBefore = false;
      (seq.items[0] as Spaced).spaceBefore = true;
    }
    seq.items.splice(at, 0, step.node);
    writeNeeds(doc, seq, needs);
  });
  return { yaml: out, id };
}

/** Adds a step that runs at the same time as another. */
export function insertBeside(yaml: string, beside: string, type: StepType): { yaml: string; id: string } {
  let id = "";
  const out = edit(yaml, (doc) => {
    const seq = stepsOf(doc);
    const needs = needsOf(seq);
    const step = newStep(doc, seq, type);
    id = step.id;
    for (const [k, v] of needs) if (v.includes(beside)) needs.set(k, [...v, id]);
    needs.set(id, needs.get(beside) ?? []);
    seq.items.splice(seq.items.findIndex((m) => idOf(m) === beside) + 1, 0, step.node);
    writeNeeds(doc, seq, needs);
  });
  return { yaml: out, id };
}

/** Removes a step and joins up the steps on either side. */
export function remove(yaml: string, id: string): string {
  return edit(yaml, (doc) => {
    const seq = stepsOf(doc);
    const needs = needsOf(seq);
    const before = needs.get(id) ?? [];
    needs.delete(id);
    const follows = (a: string, b: string): boolean => (needs.get(a) ?? []).some((n) => n === b || follows(n, b));
    for (const [k, v] of needs) {
      if (!v.includes(id)) continue;
      const rest = v.filter((n) => n !== id);
      // Skip anything another need already waits for.
      needs.set(k, [...rest, ...before.filter((b) => !rest.some((r) => r === b || follows(r, b)))]);
    }
    seq.items = seq.items.filter((m) => idOf(m) !== id);
    writeNeeds(doc, seq, needs);
  });
}

export function setNeeds(yaml: string, id: string, needs: string[]): string {
  return edit(yaml, (doc) => {
    const seq = stepsOf(doc);
    writeNeeds(doc, seq, needsOf(seq).set(id, needs));
  });
}

/** Changes a step's id everywhere it is mentioned. */
export function rename(yaml: string, from: string, to: string): string {
  const env = (s: string) => s.toUpperCase().replaceAll("-", "_");
  const escaped = from.replace(/[-]/g, "\\$&");
  return edit(yaml, (doc) => {
    for (const m of stepsOf(doc).items) {
      if (idOf(m) === from) m.set("id", to);
      for (const k of ["session", "revise"]) if (m.get(k) === from) m.set(k, to);
      if (m.getIn(["on_fail", "retry"]) === from) m.setIn(["on_fail", "retry"], to);
      const needs = m.get("needs");
      if (isSeq(needs)) needs.items.forEach((n) => isScalar(n) && n.value === from && (n.value = to));
      for (const k of ["prompt", "message", "when", "items", "title"]) {
        const v = m.get(k);
        if (typeof v === "string") m.set(k, v.replace(new RegExp(`\\bsteps\\.${escaped}\\.`, "g"), `steps.${to}.`));
      }
      const withMap = m.get("with");
      if (isMap(withMap)) {
        for (const pair of withMap.items) {
          if (isScalar(pair.value) && typeof pair.value.value === "string") {
            pair.value.value = pair.value.value.replace(new RegExp(`\\bsteps\\.${escaped}\\.`, "g"), `steps.${to}.`);
          }
        }
      }
      const run = m.get("run");
      if (typeof run === "string") m.set("run", run.replace(new RegExp(`\\bSTEP_${env(from)}_(?=OUTPUT|FIELD_)`, "g"), `STEP_${env(to)}_`));
    }
  });
}

/** Every step that finishes before the given one. */
export function ancestors(steps: StepDef[], id: string): Set<string> {
  const seen = new Set<string>();
  const walk = (id: string) =>
    steps.find((s) => s.id === id)?.needs.forEach((n) => {
      if (!seen.has(n)) {
        seen.add(n);
        walk(n);
      }
    });
  walk(id);
  return seen;
}
