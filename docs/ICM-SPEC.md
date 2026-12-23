# ICM Experimentation Specification

Status: Proposal, written 2026-12-23. Nothing in this document is implemented yet. Once features land, their live behaviour moves into [`docs/SPEC.md`](SPEC.md) and `internal/workflow/authoring.md`.

## Purpose

This specification defines a minimal, composable set of additions to Workstream so we can experiment with Interpretable Context Methodology (ICM, Van Clief & McDermott, arXiv:2603.16021) as interpreted by [`rindig/icm-architect`](https://github.com/rindig/icm-architect), and compare the results directly against standard Workstream workflows.

### Why this matters for Workstream

Workstream already has strong context hygiene defaults: Claude Code runs with `--strict-mcp-config --disable-slash-commands` (and hooks off) unless `integrations: true`, agent steps start fresh sessions unless `session:` is set, and `Workflow.Context` snapshots external files with `review_by` staleness notices.

Where the two philosophies diverge is **push vs pull**:

- **Current Workstream pushes context into prompts.** `r.contextPrompt()` (`internal/engine/prompt.go`) injects every workflow-level `context` file into every fresh agent step, `r.handover(def)` pastes upstream step outputs into downstream prompts, and `Workflow.Context` accepts only absolute or `~/` paths.
- **ICM pulls context through explicit stage contracts.** Each stage names its exact working inputs and stable factory references, explicitly lists what *not* to load, keeps state and checks (`check.md`) on disk, and aims to keep each step's full starting context under roughly 8,000 tokens.

The goal is not to replace Workstream's DAG runner or force every workflow into ICM. It is to make ICM's core mechanisms opt-in primitives in Workstream, measure what actually enters each step's context, and compare outcomes side by side.

### Out of scope

These parts of `icm-architect` are intentionally excluded from Workstream core for now:

- Non-Pipeline forms (Record library, Context map, System map, Knowledge bundle).
- Graph visualisation (`viz.py`) and generated workspace indexes (`index.py`).
- Obsidian vault or `[[wikilink]]` support.
- Vendor-specific skill loading rules.

All six features below remain backwards-compatible: existing workflows behave identically when the new fields are omitted.

---

## 1. Per-step context scoping, handover control, and `do_not_load`

### Goal

Let individual agent steps declare exactly which files they should read, suppress automatic upstream `<handover>` prose injection, and tell the agent what *not* to load.

### Workflow YAML changes (`internal/workflow/workflow.go`)

Add optional fields to `AgentSettings` (so they can be set on `defaults` or per `Step`) and `Step`:

```yaml
steps:
  - id: script
    name: Write script
    type: agent
    handover: none            # auto (default) | none
    context:                  # overrides workflow-level context when set; [] means none
      - ~/workstream-context/voice.md           # reference (factory, snapshotted at launch)
      - stages/01_research/output/research.md   # working (workspace-relative)
    do_not_load:
      - stages/01_research/references/
      - _shared/
      - runs/
    prompt: |
      Draft the script from research.md in the tone of voice.md.
```

Proposed struct additions:

- `Step.Context []string` (`yaml:"context,omitempty" json:"context"`): nil means inherit `Workflow.Context`; an explicit empty list `[]` means load no context files for this step.
- `Step.DoNotLoad []string` (`yaml:"do_not_load,omitempty" json:"do_not_load,omitempty"`): paths, globs, or descriptions rendered as a negative scoping instruction.
- `AgentSettings.Handover string` (`yaml:"handover,omitempty" json:"handover,omitempty"`): `""` or `"auto"` (default, current behaviour) or `"none"` (omit `r.handover(def)`).

Note: preserve the `nil` vs empty slice distinction in JSON (the same pattern `Step.Show` already uses in `internal/workflow/workflow.go`).

### Path resolution & validation (`internal/workflow/context.go`, `workflow.go`)

- Classify each entry in `Step.Context`:
  - **Reference (factory):** starts with `/` or `~/`. Loaded and snapshotted at run start via `LoadContext` (same UTF-8 regular-file check, `review_by` staleness check, and 256 KiB total cap as today).
  - **Working (product):** relative path inside the run workspace. Must not escape the workspace root (reject `..` escaping root and `.git/`). Resolved and read right before the step attempt starts, not at run launch, because an earlier step creates it.
- `Workflow.Context` keeps its current rule (absolute or `~/` only), because workflow-level context is read at launch before any step runs.
- Reject unknown values for `handover` (only `""`, `"auto"`, `"none"`).
- Reject `handover: none` only if there is a conflict? No: `session:` and `handover: none` can coexist (a forked session already has its own history and does not inject `<handover>` for the forked step anyway). Document that `handover: none` suppresses `<handover>` from *other* `needs` steps.
- `context:` on a `shell`, `handoff`, or `foreach` step is a validation error.

### Prompt assembly (`internal/engine/prompt.go`)

- Replace `r.contextPrompt()` with a step-scoped helper `r.stepContextPrompt(def)`:
  - When `def.Context == nil`, use `r.Context` (exact current behaviour).
  - When `def.Context != nil`, include only the resolved reference and working files listed on `def.Context`, labelling each with `kind="reference"` or `kind="working"`:
    ```xml
    <context file="stages/01_research/output/research.md" kind="working">
    ...
    </context>
    ```
- If `len(def.DoNotLoad) > 0`, append a short block before the task:
  ```text
  Do NOT load or read: stages/01_research/references/, _shared/, runs/
  ```
- When effective `handover == "none"`, skip `r.handover(def)` in `startPrompt`. Template references (`{{steps.foo.output}}`) still work if an author explicitly asks for them.

### Acceptance criteria

- Existing workflows with only workflow-level `context` produce identical prompts.
- A step with `context: []` and `handover: none` receives neither `<context>` nor `<handover>`.
- A step naming a workspace-relative file created by an earlier step receives that file's contents at attempt start, and fails validation if the path escapes the workspace.
- `do_not_load` appears verbatim in `Attempt.Prompt` and is recorded in the attempt's context manifest (item 4).

---

## 2. Contract-file steps, `check.md` verdicts, and workspace scaffolding

### Goal

Support `icm-architect`'s L2 `stage-CONTEXT.md` file as a first-class step definition, store non-human check verdicts on disk as `check.md`, and optionally seed a run workspace from a template folder.

### Workflow YAML changes (`internal/workflow/workflow.go`)

```yaml
scaffold: templates/article-pipeline   # optional: copied into workspace at run start

steps:
  - id: script
    name: Write script
    type: agent
    contract: stages/02_script/CONTEXT.md
    check_file: stages/02_script/output/check.md
    on_fail:
      to: script
      max: 2
```

Proposed fields:

- `Workflow.Scaffold string` (`yaml:"scaffold,omitempty" json:"scaffold,omitempty"`): path relative to the workflow's source directory (or absolute/`~/`).
- `Step.Contract string` (`yaml:"contract,omitempty" json:"contract,omitempty"`): workspace-relative path to a markdown contract file. Mutually exclusive with `Step.Prompt`.
- `Step.CheckFile string` (`yaml:"check_file,omitempty" json:"check_file,omitempty"`): workspace-relative path to a check verdict file. Allowed on `agent` and `shell` steps.

### `scaffold` behaviour (`internal/engine/engine.go`, `internal/workspace/`)

- Before `advance(r)` runs on launch (after creating the workspace and before `workspace.Snapshot`? Wait: snapshot **before** scaffolding if we want scaffolded files visible in Changes, or **after** scaffolding so Changes reflects only agent/human edits. Recommendation: copy scaffold before `workspace.Snapshot` so run diffs show work done, not boilerplate template files; record the scaffold source path and file list on `Run`).
- Reject paths containing `..` escaping the source root, and refuse to copy `.git/`.
- Do not overwrite existing files in `repo` workspaces; fail launch with a clear error listing colliding paths (or add `scaffold_mode` later if needed). In `new` and `scratch` workspaces, copy the full tree cleanly.

### `contract` behaviour (`internal/engine/prompt.go`, `internal/workflow/`)

A contract file follows the `icm-architect` `stage-CONTEXT.md` shape:

```markdown
# 02_script - turn research into a script

One job: write the script from the research output.

## Inputs
- Working (this run): `../01_research/output/research.md`
- Reference (every run): `../../_shared/voice.md`
- Reference (every run): `references/structure.md`

Do NOT load: other stages' references, earlier runs, the whole `_shared/` folder.

## Process
1. If an input is missing or empty, stop and say which.
2. Draft to the structure in structure.md, in the tone of voice.md.

## Outputs
- `script_draft.md` -> `output/`

## Check
...
```

When a step sets `contract:`:

- Read the contract file from the workspace at attempt start (failing the step if missing or non-UTF-8).
- Parse any backticked paths in list items under `## Inputs` (relative to the contract file's directory first, falling back to the workspace root, matching `links.py`'s resolution rule). Use them for pre-flight validation (item 3) and boundary drift tracking (item 4).
- Do **not** auto-inline the referenced files unless the step also lists them in `context:` (to let us test pure agent-reads-via-tools vs engine-injected files). Optionally expose a convenience flag `inline_inputs: true` later if experiments show injection helps.
- Parse any `Do NOT load:` line inside the contract and merge it into the step's effective `do_not_load` list for manifest/drift tracking.
- Send the contract contents as the step prompt, followed by the standard `produces` / `verdict` / `check_file` suffix if applicable.

### `check_file` behaviour (`internal/engine/engine.go`)

- When `def.CheckFile` is set on a step, append an instruction (for agent steps) stating that the step must write `def.CheckFile` with first line `pass` or `fail: <why>`.
- When the step finishes (and is not paused on `NEEDS HUMAN:`), read `def.CheckFile` from the workspace:
  - Missing or empty: fail the step with an explicit message (same spirit as missing `produces`).
  - First non-empty line trimmed, case-insensitive:
    - `pass`: record verdict PASS.
    - `fail: <reason>` (or bare `fail`): record verdict FAIL with `<reason>` fed into `on_fail` (if configured), otherwise fail the step.
    - Anything else: fail the step reporting the malformed first line.
- If both `verdict: true` and `check_file:` are set, reject at workflow validation time so there is one unambiguous source of truth for pass/fail.
- For `shell` steps with `check_file:`, the engine reads `def.CheckFile` after exit 0 (non-zero exit still fails as today).

### Acceptance criteria

- A scaffolded run starts with the template directory tree copied into its workspace without polluting `ChangesView` with boilerplate.
- An agent step with `contract:` runs without an inline `prompt:` and records the contract file's path and content in its attempt prompt/manifest.
- A malformed, missing, or `fail: <reason>` `check.md` stops the run or triggers `on_fail` with `<reason>` carried to the target step.

---

## 3. Deterministic pre-flight checks

### Goal

Match `stage-CONTEXT.md` ("If an input is missing or empty, stop and say which") and `icm-architect`'s `_tools/` philosophy by catching broken inputs deterministically before spending LLM tokens.

### Behaviour (`internal/engine/engine.go`, `internal/workflow/`)

Before launching an agent attempt, verify every declared working input:

1. Entries in `def.Context` that are workspace-relative paths.
2. Backticked paths extracted from `## Inputs` in `def.Contract` (if set).

For each path:

- Resolve relative to the contract file directory (for contract inputs) or workspace root (for `def.Context`), rejecting escapes outside the workspace root.
- Confirm the file exists, is a regular file (or directory if trailing `/`), and is non-empty (size > 0 bytes for files).
- If any input fails verification:
  - Do **not** start the harness process.
  - Record an attempt (or step error event) listing every missing/empty/escaping path and mark the step `Failed` (or wait for human intervention/retry).

### Optional `preflight` shell check

No new YAML step type is needed beyond Workstream's existing `shell` steps. Document a recommended pattern in `internal/workflow/authoring.md` (when implemented) showing how to run deterministic checks (for example, `_tools/links.py`, `_tools/quotes.py`, or frontmatter checks) as a `shell` step with `on_fail` before advancing to the next stage.

### Acceptance criteria

- Starting an agent step with a missing or zero-byte declared working input fails immediately without invoking the harness binary.
- Error output names the exact missing or empty path(s) and where they were declared (`context` or `contract` line).

---

## 4. Context manifest, token budget meter, and boundary drift

### Goal

Make what enters each step auditable instead of hiding it inside a single raw `Attempt.Prompt` string, surface the ~8,000-token ICM target, and show whether agents stayed inside their declared input boundary.

### Data model (`internal/engine/run.go`)

Add a structured manifest to `Attempt`:

```go
// ContextSource accounts for one chunk of starting context sent to a step.
type ContextSource struct {
	Kind   string `json:"kind"`             // system | reference | working | handover | contract | prompt | suffix
	Label  string `json:"label"`            // file path, step ID, or short name
	Bytes  int    `json:"bytes"`
	Tokens int    `json:"tokens"`           // deterministic estimate
}

// ContextManifest records what entered an attempt and what the agent read.
type ContextManifest struct {
	Sources      []ContextSource `json:"sources"`
	TotalBytes   int             `json:"total_bytes"`
	TotalTokens  int             `json:"total_tokens"`
	BudgetTokens int             `json:"budget_tokens,omitempty"`
	OverBudget   bool            `json:"over_budget,omitempty"`
	DeclaredRead []string        `json:"declared_read,omitempty"`
	DoNotLoad    []string        `json:"do_not_load,omitempty"`
	ActualRead   []string        `json:"actual_read,omitempty"`
	OutOfScope   []string        `json:"out_of_scope,omitempty"`   // read, not in DeclaredRead
	ForbiddenHit []string        `json:"forbidden_hit,omitempty"`  // read, matches DoNotLoad
}
```

Add `Context *ContextManifest` (`json:"context,omitempty"`) to `Attempt`.

### Token estimation and budget enforcement (`internal/workflow/workflow.go`, `internal/engine/`)

- Estimate tokens deterministically without extra model calls (for example, `ceil(len(text) / 4)` for ASCII-heavy text, clearly labelled as an estimate in the UI). Keep the estimator in one small helper so it can be refined later.
- Add optional fields on `AgentSettings` (inheritable from `defaults`):
  - `ContextBudget int` (`yaml:"context_budget,omitempty" json:"context_budget,omitempty"`): target ceiling in estimated tokens (for example, `8000`). Zero means unset.
  - `BudgetAction string` (`yaml:"budget_action,omitempty" json:"budget_action,omitempty"`): `"warn"` (default when `context_budget > 0`) or `"fail"`.
- On `"warn"`, record `OverBudget: true` and emit a `KindNotice` event in step activity.
- On `"fail"`, do not launch the harness; fail the step with the per-source breakdown showing what pushed it over budget.

### Boundary drift tracking

- After an agent attempt finishes (and incrementally while streaming if convenient), parse tool-call events in `runs/<id>/events/<step>.<attempt>.jsonl` for file reads (e.g. `Read`, `Grep`, `Glob` paths across `claude` and `pi` event formats).
- Normalise paths relative to the workspace root and store unique paths in `ActualRead`.
- Populate:
  - `OutOfScope`: paths read that are not in `DeclaredRead` (only computed when the step explicitly declared `context:` or `contract:` inputs).
  - `ForbiddenHit`: paths read that match any entry/prefix/glob in `DoNotLoad`.

### UI changes (`web/src/pages/Run.tsx`)

- Add a dedicated **Context** panel/tab for each attempt (alongside Activity and Prompt):
  - Stacked bar or compact table showing bytes and estimated tokens per `ContextSource` (`system`, `reference`, `working`, `handover`, `contract`, `prompt`, `suffix`), plus total vs `budget_tokens`.
  - List of `Run.Context` / step context files with links to open them where workspace-relative.
  - **Scope adherence** list comparing `DeclaredRead` vs `ActualRead`, highlighting `OutOfScope` (amber) and `ForbiddenHit` (red).
- Keep the existing raw Prompt tab unchanged so the exact rendered text remains inspectable.

### Acceptance criteria

- Every new agent attempt records a `ContextManifest` whose source bytes sum to the exact prompt plus system prompt sent.
- Setting `context_budget: 8000` with `budget_action: fail` blocks a step whose estimated starting context exceeds 8,000 tokens before invoking the harness.
- In `Run.tsx`, a user can inspect `Run.Context` and per-step sources without digging through raw `Attempt.Prompt`.
- Tool reads matching `do_not_load` are surfaced in `ForbiddenHit` and shown in the UI.

---

## 5. Per-step snapshots and attributed human edits

### Goal

Support ICM's per-stage inspection and U-curve measurement by showing what each step changed (not only the cumulative run diff) and recording when a person edits an artifact at a checkpoint.

### Per-step workspace snapshots (`internal/workspace/`, `internal/engine/`)

- Reuse the existing temporary-index `workspace.Snapshot` mechanism (`internal/workspace/workspace.go`) to record a git tree/commit ref before and after each step attempt (store refs on `Attempt`: `BaseBefore`, `BaseAfter`, or similar).
- Never create commits on the user's branch; keep snapshot refs internal to the temporary index / hidden refs as today.
- Add an API endpoint (or query params on the existing changes endpoint), e.g.:
  - `GET /api/runs/{run}/changes?step=<id>&attempt=<n>`
  - Returning the unified diff between that attempt's before and after snapshots (and omitting query params keeps the existing diff against `Workspace.Base`).
- Update `ChangesView` in `web/src/pages/Run.tsx` with a selector for **Whole run** or any individual step/attempt.

### Attributed human edits (`internal/server/server.go`, `internal/engine/`)

- When `PUT /api/runs/{run}/file` writes a file:
  - Record an edit entry on the run (e.g. `HumanEdit{Path, Timestamp, StepID, BytesBefore, BytesAfter, LinesAdded, LinesRemoved}`) in `run.json` and append an event to the active/waiting step's event log if the run is paused at a `handoff`.
  - Track early-stage vs late-stage edit counts so comparisons (item 6) can test ICM's U-curve hypothesis.
- Add an optional `notify_edits: bool` field on `handoff` steps (default `false`):
  - When `false` (default), the next agent step sees only the updated file on disk (testing pure disk-state ICM).
  - When `true`, prepend a brief notice naming the files edited by a person at the handoff so the next agent knows to treat those edits as intentional.

### Acceptance criteria

- `ChangesView` can display the diff introduced by step 2 alone, separate from step 1 and from manual edits.
- Editing a markdown artifact in the browser while paused at a `handoff` records a `HumanEdit` entry with line/byte delta.
- With `notify_edits: false`, no extra prompt text is injected into the next step.

---

## 6. Generalising `Compare` to workflow variants

### Goal

Today `POST /api/compare` (`internal/server/compare.go`) runs 2–6 harness/model contenders on the same single-step `compare.yaml`. To evaluate whether ICM outperforms standard Workstream workflows, `Compare` must run 2–6 **workflow variants** on the same repo commit and inputs.

### API changes (`internal/server/compare.go`)

Extend `POST /api/compare` while keeping existing `contenders` requests working unchanged:

```json
{
  "repo": "/path/to/repo",
  "variants": [
    {
      "label": "Baseline (push)",
      "workflow": "source/baseline.yaml",
      "inputs": { "task": "..." },
      "harness": "claude",
      "model": "sonnet"
    },
    {
      "label": "Scoped ICM",
      "workflow": "source/icm-scoped.yaml",
      "inputs": { "task": "..." },
      "harness": "claude",
      "model": "sonnet"
    }
  ],
  "budget_usd": 5.0
}
```

Rules:

- Accept either `contenders` (legacy single-task harness/model comparison) or `variants` (workflow comparison), with 2 to 6 entries. Reject requests providing both or neither.
- All variants run from the same resolved repo commit, each in its own git worktree, so differences are attributable to workflow structure and context policy rather than moving code.
- If `inputs` are shared at the top level, merge per-variant `inputs` on top.

### Comparison metrics

Extend `comparisonReply` and `web/src/pages/Compare.tsx` with ICM-relevant metrics per run:

| Metric | Source | What it measures |
|---|---|---|
| Status / winner / keep | existing | Overall outcome |
| Cost (USD) & duration | existing | Resource cost |
| Total tokens & turns | existing | Cumulative efficiency |
| **Peak starting context** | max `Attempt.Context.TotalTokens` | Whether scoping kept steps small (ICM ~8k target) |
| **First-pass check rate** | steps passing `verdict` / `check_file` without `on_fail` retry | Rework avoided by scoping/checks |
| **Boundary drift** | sum of unique `OutOfScope` / `ForbiddenHit` counts | Whether agents stayed inside contracts |
| **Human-edit delta** | sum of `HumanEdit` lines changed (broken down by step index) | Tests ICM's U-curve of editing |
| Changed files / lines | existing | Final diff footprint |

### Side-by-side output comparison UI (`web/src/pages/Compare.tsx`)

- Add a comparison viewer below the metrics table allowing the user to pick two runs and view:
  - Unified diff or side-by-side comparison of their final changes (against the shared base commit) or a chosen artifact path (for example, `output/final.md`).
  - Side-by-side peak context breakdown (`ContextManifest` totals per step).

### Acceptance criteria

- Existing `POST /api/compare` calls using `contenders` work without changes.
- A `variants` comparison launches 2–6 different workflow YAMLs against the same commit in separate worktrees.
- The Compare page displays peak starting context tokens, first-pass check rate, boundary drift, human-edit delta, and a side-by-side diff of any two runs.

---

## Suggested experiment matrix

Once items 1, 4, and 6 are built (even before items 2, 3, and 5), run a 4-way comparison on one real repeating task:

| Variant | Configuration | What it isolates |
|---|---|---|
| **V1: Baseline** | Workflow-wide `context`, `handover: auto`, inline prompts | Standard Workstream control |
| **V2: Scoped ICM** | Fresh sessions, `handover: none`, per-step `context` + `do_not_load` | Explicit positive/negative scoping vs push handover |
| **V3: Scoped ICM + checks** | V2 + pre-flight checks + `check_file` / shell link-or-quote checks | Early deterministic stops vs downstream rework |
| **V4: Pure single-agent ICM** | One agent step in a scaffolded workspace with `AGENTS.md` + `CONTEXT.md` routing, no DAG | `icm-architect`'s core claim: structure vs multi-step orchestration |

## Recommended build order

1. **Phase 1 (minimal experiment slice):** Item 1 (`Step.Context`, `handover`, `do_not_load`) + Item 4 (`ContextManifest`, `context_budget`, Context UI tab, drift tracking). Enough to run V1 vs V2 and V4 manually.
2. **Phase 2 (contract-on-disk ICM):** Item 2 (`scaffold`, `contract`, `check_file`) + Item 3 (pre-flight input verification). Enables V3 cleanly.
3. **Phase 3 (measurement & comparison):** Item 5 (per-step snapshots, `HumanEdit` attribution) + Item 6 (workflow-variant `Compare` and side-by-side diff).

## Open design decisions

1. **Token estimator:** `ceil(bytes / 4)` is zero-dependency and deterministic, which is fine for comparing relative prompt sizes and enforcing soft budgets. Confirm whether a harness-reported input token count (when available) should also be shown beside the estimate rather than replacing it.
2. **Working input freshness with `session:` forks:** When a step forks an earlier session (`session: <step>`) and also declares workspace-relative `context:`, it should still inject newly requested files that were not already injected in the parent session (without duplicating `Run.Context`).
3. **Contract input resolution:** If a contract file under `stages/02_script/CONTEXT.md` references `../01_research/output/research.md`, confirm whether `Links` resolution checks relative to the contract directory first and workspace root second (matching `icm-architect`'s `links.py`).
4. **Scaffold collision handling:** Confirm that refusing to overwrite existing files in `repo` workspaces is preferred over a silent merge or overwrite flag.
5. **Boundary drift for `Grep` / `Glob`:** Decide whether a broad `Grep` over `.` counts as `OutOfScope` or only direct file reads (`Read`) and matched results. Counting direct file reads first avoids noisy false positives while still catching agents that read forbidden files.
