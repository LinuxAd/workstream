# Workstream Project Review

**Scope:** Review of the `workstream` codebase (Go backend, React/TypeScript frontend, CLI, Pi extension) and the companion starter workflows in `../workstream-workflows`, evaluated specifically for a **single user working on home projects with limited time and budget**.

---

## 1. Executive Summary

For a "vibe-coded" project, Workstream is **surprisingly well-engineered**. The core architecture—a single Go binary serving an embedded React SPA, plain JSON/JSONL persistence with atomic writes, `git worktree` isolation, real localhost security hygiene, and a passing race-tested suite (`go test -race ./...` + TypeScript + 27 Vitest tests)—is clean, maintainable, and genuinely well-suited to a solo user running locally.

Its strongest idea—**async workflows with first-class human handoffs**—fits the real cadence of home projects (20–45 minute evening/weekend windows) unusually well. You can kick off a task, walk away, get notified when your judgement is actually needed, inspect a focused plan or diff, and steer without babysitting a terminal.

However, **the current defaults and starter workflows are tuned like a high-budget team pipeline rather than a time- and budget-conscious solo setup**:

- **Token spend has few guardrails.** None of the starter workflows set `budget_usd` or `effort`; there is no run-level or global spend ceiling; Pi silently ignores `budget_usd`; token/cache counts aren't tracked; and `foreach` parent runs display `$0.00` instead of rolling up child costs.
- **Several workflows burn 3x–10x more tokens than needed** via hardcoded `opus` steps, LLM-driven `git commit` / `gh pr create` steps, redundant Opus review loops right before a human approval handoff, 4x repo re-ingestion in `repo-review`, and resuming cold sessions across human handoffs after Anthropic's 5-minute prompt cache has expired.
- **A handful of rough edges slow down solo iteration**: dirty worktrees block deleting failed runs from the UI, fresh worktrees lack `.env` / `node_modules` / `.venv`, nested `on_fail` loops silently multiply retry counts, Yolo mode's JSON parser rejects Markdown-fenced JSON, and Pi's `read` permission mode strips `bash` completely (breaking `git diff` / web research in read-only steps).

---

## 2. Codebase & Architecture Review

### What Is Genuinely Strong (Keep As-Is)

- **Zero-ops local-first design:** Go stdlib `net/http` + embedded frontend + plain files under `~/.workstream` (`internal/engine/engine.go:129` uses atomic `.tmp` + `os.Rename`). Easy to inspect, back up, and debug without a database.
- **Solid local security posture:**
  - Host and Origin verification against localhost (`internal/server/server.go:215`) prevents DNS rebinding and cross-origin CSRF.
  - Go `os.OpenRoot` confinement (`internal/workspace/workspace.go:283`) prevents symlink/path traversal when reading or editing workspace files.
  - Shell steps receive inputs and prior outputs via bounded, NUL-stripped environment variables (`INPUT_*`, `STEP_*_OUTPUT`, capped at 32 KB in `internal/workflow/template.go:181`) rather than string interpolation, avoiding shell injection.
  - `handoverPrompt` (`internal/engine/prompt.go:108`) explicitly frames prior agent output as history rather than instructions to mitigate prompt injection.
  - `MaxBytesReader` on HTTP bodies and `ReadTimeout` on the HTTP server are both in place.
- **Clean prompt & handover mechanics:** `internal/engine/prompt.go` deduplicates handovers when `{{steps.<id>.output}}` is already referenced in a prompt, skips handing over a step whose session is being resumed, and bounds handover tails (`12,000` bytes).
- **Real test coverage:** All 8 Go packages pass under `go test -race ./...`, and frontend checks (`tsc --noEmit`, Vitest) pass cleanly.
- **Practical escape hatches:** Terminal / Herdr session takeover (`internal/server/terminal.go`, `internal/server/herdr_run.go`), `NEEDS HUMAN:` mid-step escalation, CLI subcommands (`internal/cli/cli.go`), and the Pi extension (`pi-extension/index.ts`) mean you are never trapped in the web UI.

### Concrete Bugs, Gaps & Rough Edges

1. **Yolo mode fails on Markdown-fenced JSON (`internal/engine/yolo.go:54`)**
   - `parseYoloDecision` feeds raw `res.Output` directly into `json.NewDecoder` with `DisallowUnknownFields()`. If the model wraps its answer in ```` ```json ... ``` ```` or adds a single sentence of preamble—common even when prompted "no Markdown"—the step fails immediately.
   - Notably, `internal/server/server.go:685` (`draft`) already implements a `fenced()` helper for the exact same LLM quirk.
2. **Pi harness ignores `budget_usd` and breaks read-only workflows (`internal/harness/pi.go:21-47`)**
   - `req.BudgetUSD` is never checked or enforced in `pi.go`, even though `piStream` already sums `s.cost` live on every assistant message (`pi.go:164`) and could cancel the step context when exceeded.
   - `permissions: read` passes `--tools read,grep,find,ls --no-mcp`, removing `bash` and web tools entirely. Unlike Claude's `read` mode (which allows `git log/diff/show/status`, `ls`, `WebSearch`, `WebFetch` in `claude.go:24-26`), a Pi `read` step cannot inspect `git diff` or run web searches—breaking `review`, `repo-review`, and `research` on Pi.
   - `edit`, `auto`, and `full` are all treated identically (unrestricted) on Pi.
3. **Nested `on_fail` loops multiply silently (`internal/engine/engine.go:831-846`)**
   - When a check step passes, `s.Loops` resets to `0` (`engine.go:831`). When a downstream reviewer (`review`) fails and calls `sendBack(r, "build", ...)`, `check` gets a brand-new set of retries on *every* review loop.
   - In `add-feature.yaml` (`check` max 3, `review` max 2), a single run can execute `build` up to `(3 + 1) × (2 + 1) = 12` times, all appending to the same resumed session. Clicking **Revise** (or Yolo picking `revise` in `yolo.go:162`) calls `r.clearLoops()`, multiplying the budget again.
4. **Foreach parent runs report `$0.00` and orphan children on delete (`internal/engine/run.go:253-257`, `web/src/pages/Run.tsx:76`, `internal/engine/engine.go:1078`)**
   - `Summary.CostUSD` and `RunView` only sum `Attempts` on the run itself, never rolling up child runs' costs. A `foreach` batch that spends $18 displays `$0.00` on the parent row.
   - Deleting a finished parent run does not clean up its child runs or their worktrees.
5. **Failed/abandoned repo runs cannot be deleted from the UI (`internal/workspace/workspace.go:103-112`, `internal/engine/engine.go:1088`)**
   - `RemoveWorktree()` calls `git worktree remove` without `--force`. Whenever an agent fails mid-edit and you want to bin the run, Workstream refuses and makes you manually clean up `~/.workstream/worktrees/<id>` in a terminal.
   - Even after a clean delete, `workstream/<slug>-<id>` branches are left behind in your repo indefinitely.
6. **Fresh git worktrees lack untracked project environment (`internal/workspace/workspace.go:83-99`)**
   - There is no worktree setup hook. Fresh worktrees do not have `.env`, `node_modules/`, `.venv/`, or local build caches. On typical JS/Python/Rust home projects, agents either fail `check.sh` or burn turns and tokens running `npm install` / recreating local config on every run.
7. **Blind spots in cost and token observability (`internal/harness/claude.go:71`, `internal/harness/pi.go:97`, `web/src/pages/Runs.tsx`)**
   - Only `CostUSD` and `Turns` are recorded—not `input_tokens`, `output_tokens`, `cache_read_tokens`, or `cache_creation_tokens`, even though both Claude and Pi stream them. You cannot tell if a $1.80 step was expensive because of a cold prompt cache, huge tool outputs, or long reasoning.
   - `RunsPage` has no search, repo filter, or spend totals (daily/weekly/monthly/per-project).
8. **Minor inconsistencies & maintenance quirks:**
   - `add-feature.yaml` and `idea-to-project.yaml` leave `review` at default `permissions: auto` (contradicting `internal/workflow/authoring.md`, which advises `permissions: read`).
   - Workflow Builder's AI drafter (`internal/server/server.go:675`) hardcodes `Model: "sonnet"` with no budget cap or configurable model.
   - `LaunchAgent` override (`internal/engine/engine.go:660-675`) replaces *every* step's model with a single model, flattening multi-tier workflows instead of remapping tiers.
   - Categories (`wellness`, `gaming`, `programming`, `work`, `life advice`, `brainstorming`, `problem solving`) are hardcoded across Go and TypeScript (`web/src/lib/category.ts`).
   - `e.save(r)` writes and renames `run.json` synchronously while holding `e.mu` (`engine.go:272`)—fine for a few runs, but worth decoupling if you use large parallel `foreach` batches.
   - Known HTTP/1.1 SSE 6-tab browser limit (`docs/SPEC.md` §10).

---

## 3. How Well Is This Built for a Single User on Home Projects?

### Where It Fits Great

- **Matches fragmented solo time:** Home projects rarely get 4 uninterrupted hours. Firing off a spec, prototype, or refactor before dinner and resolving a 2-minute handoff before bed turns tiny pockets of personal time into real progress.
- **No infrastructure tax:** Single binary, local files, uses your existing Claude Code or Pi login. Nothing to host, update, or pay monthly for.
- **Safe experimentation:** Git worktrees + diff view + local-only delivery default let you try ambitious refactors without risking your main branch.
- **Good "escape hatch" ergonomics:** When a step gets 85% there, taking over the session in a terminal/Herdr or directly editing `.workstream/plan.md` at a handoff saves re-running the whole pipeline.

### Where It Creates Friction for a Solo Dev

- **Too much ceremony for small tasks:** Maintaining a separate git repo of YAML files, filling out the start form, waiting through two formal handoffs, and running 5–6 separate agent sessions is slower and pricier than a single interactive Claude/Pi session for routine 15-minute tweaks.
- **No personal-budget safety net:** Solo devs either pay out-of-pocket per API token or work under Claude Pro/Max 5-hour & weekly quotas. Without a global/run budget ceiling, a cheap-mode preset, or a pre-run complexity warning, it is too easy for a single `add-feature` or Yolo run to chew through a session quota.
- **Worktree friction on real home repos:** Missing `.env` / `node_modules` / `.venv`, inability to force-delete dirty failed worktrees from the UI, and accumulating `workstream/*` branches add annoying housekeeping.
- **Prompt-cache mismatch with async human handoffs:** A solo user frequently steps away for 15 minutes to 12 hours when a handoff waits—long past Anthropic's 5-minute prompt cache TTL—yet the starter workflows chain `session:` right across those handoffs (see Section 5).

---

## 4. Playbooks & Workflows: What Benefits vs. What Doesn't

### Audit of the Current Starter Workflows (`../workstream-workflows`)

| Workflow | Steps (Agents) | Models Used | Verdict for a Solo Home-Project User |
|---|---|---|---|
| `idea-to-project.yaml` | 9 (5 agents) | `opus` ×3, `sonnet` ×1, default ×1 | **Strong fit (with cheaper models).** Steering at `brief` and `spec` prevents expensive wrong turns on greenfield ideas. Over-modelled: `brief` and `review` rarely need `opus`, and `commit` does not need an agent at all. |
| `meal-planning.yaml` | 7 (3 agents) | `opus` ×2, `sonnet` ×1 | **Great workflow pattern, wildly over-modelled.** Gathering calendar/rules → structured kitchen-stock form → generated plan → saved file is a textbook repeatable personal workflow. Running `opus` for `plan` *plus* an `opus` `review` loop (`max: 2` = up to 6 Opus calls!) right before a human `approve` handoff is pure waste. `haiku` (`days`) + `sonnet` (`plan`) + human review (drop `review` step) will give ~95% identical quality at ~10% of the cost. |
| `add-features.yaml` | 1 `foreach` | delegates to `add-feature` | **Good fit for true batch backlogs** (3–10 independent items), *if* wrapped around a leaner child workflow and a parent budget cap. Right now it multiplies `add-feature`'s high cost with `$0.00` shown on the parent. |
| `research.yaml` | 5 (4 agents) | `sonnet` ×3 (default), `opus` ×1 | **Good fit for big decisions** (e.g. choosing self-hosting hardware or an architecture). Overkill for everyday questions; works better with fast/cheap models for the 3 gatherers and `sonnet` for `report`. |
| `add-feature.yaml` | 9 (5 agents) | `opus` ×2, `sonnet` ×2, default ×1 | **Good only for medium/large features (>1 hour of work).** Too heavy for small home-project features: up to 12 `build` attempts + 3 `opus` reviews + separate `sonnet` `commit` and `pull-request` sessions. Needs a leaner solo sibling (`quick-feature.yaml`). |
| `fix-bug.yaml` | 9 (5 agents) | `opus` ×1, `sonnet` ×2, default ×2 | **Poor ROI for typical home-project bugs.** 5 agent sessions and 2 handoffs to fix a bug is heavy unless the bug is genuinely elusive and needs isolated reproduction + deep root-cause diagnosis. |
| `repo-review.yaml` | 10 (6 agents) | `opus` ×1, `sonnet` ×1, default ×4 | **Poor token efficiency on small/medium repos.** Three separate fresh sessions read the whole repo in parallel, then an `opus` `merge` step reads the code behind every finding a *fourth* time. Better collapsed into one focused pass or scoped to a git diff / subdirectory. |
| `tour.yaml` | 4 (2 agents) | `haiku` | **Great onboarding example**—and notably the *only* workflow using `haiku`. |

### Playbooks That Benefit Strongly from Workstream

1. **Repeatable personal/home-ops routines with external inputs + human curation:** Meal planning, weekly review / journal synthesis, invoice/receipt sorting, release notes/changelogs, homelab config audits.
2. **Greenfield scaffolding & specs (`idea-to-project`):** High leverage from a human handoff between brief/spec and code generation, because a 2-minute correction before building saves 100k+ wasted build tokens.
3. **Batch/fan-out chores (`foreach`):** Adding tests across 6 packages, migrating 8 files/modules to a new API, generating documentation or fixtures for a list of items.
4. **Substantial, well-scoped features (>1–2 hours of coding):** When you genuinely want plan approval, worktree isolation, automated test loops, and a clean diff to review later.

### Playbooks That Do NOT Benefit from Workstream (Use Interactive Claude/Pi Instead)

1. **Small bug fixes & minor tweaks (<20 minutes):** Multi-step YAML graphs add startup friction, waiting latency, and 3x–5x token overhead over a single interactive session.
2. **Exploratory, visual, or creative tinkering:** CSS/UI styling, game feel, prototyping an unfamiliar library, hardware/IoT debugging—anything that relies on tight 10-second human feedback loops.
3. **One-off chores:** Authoring and debugging a workflow takes 10–30 minutes. Unless you'll run it at least ~3–5 times (or need async worktree isolation), writing YAML is negative ROI.
4. **Mechanical git/CLI operations as LLM steps:** Dedicated `commit` and `pull-request` agent steps spin up a full coding harness (system prompt + repo inspection + tool calls) to do what a 10-line shell script (optionally paired with a single-turn Haiku commit-message call) does deterministically for fractions of a cent.
5. **Automated LLM `review` loops on subjective or human-reviewed outputs:** Having an LLM critique another LLM's prose, meal plan, or tiny diff right before *you* review it anyway doubles/triples spend for minimal gain.
6. **Whole-repo parallel fan-out reviews on small personal projects:** Splitting into 3 parallel cold sessions multiplies repo-reading input tokens by 3x–4x without finding proportionally more real bugs than a single well-structured prompt.

---

## 5. How to Minimise Token Spend & Achieve the Best Results

### Immediate Zero-Code Tactics (You Can Do Today)

1. **Stop chaining `session:` across human handoffs (the 5-minute prompt-cache trap).**
   - In `add-feature.yaml` (`build` uses `session: plan`), `fix-bug.yaml` (`fix` uses `session: diagnose`), and `idea-to-project.yaml` (`spec` uses `session: brief`), there is a human handoff between the two steps.
   - If you take more than 5 minutes to approve a handoff, Anthropic's prompt cache expires. Resuming/forking the old session replays the entire exploration history (often 50k–150k tokens of file reads and greps) at **full uncached input price**—even though the previous step already distilled its findings into `.workstream/plan.md` or `brief.md`.
   - **Rule:** Drop `session:` after any human handoff when the previous step writes a clean artifact file. Start the next step fresh and point it at the artifact. Keep `session:` *only* between immediately consecutive automated steps (e.g. `reproduce` → `diagnose` with no handoff between them) where the cache stays hot.
2. **Match model tier strictly to cognitive difficulty.**
   - **Haiku / fast cheap model:** Extraction, date/calendar parsing (`meal-planning.days`), commit message generation, PR body drafting, simple research gathering.
   - **Sonnet / mid-tier:** 90% of coding, planning, standard code review, and meal/report generation.
   - **Opus / frontier:** Reserve strictly for genuinely hard architecture specs or elusive multi-file bugs—never for meal plans, merging review bullet lists, or routine CRUD features.
   - *Tip:* If using Pi (`Settings → Models for Pi`), map `haiku`, `sonnet`, and `opus` to cost-effective OpenRouter/provider models (e.g. Flash/Mini → Sonnet/DeepSeek/Qwen → Frontier) so every existing workflow gets cheaper automatically without editing YAML.
3. **Set `effort` and `budget_usd` in every workflow's `defaults:`.**
   - Today, *zero* starter workflows set `effort` or `budget_usd`. Setting `effort: medium` (or `low` on simple steps) and `budget_usd: 1.50` in `defaults:` prevents runaway reasoning loops immediately on Claude Code.
4. **Replace `commit` and `pull-request` agent steps with shell steps.**
   - Either have the `build`/`fix` step write a 3-line `.workstream/commit-msg.txt` while it already has full context, and let a zero-token `shell` step run `git add -A && git commit -F .workstream/commit-msg.txt` (plus `gh pr create --fill` for PRs). This eliminates 1–2 full Sonnet sessions on every single coding run.
5. **Tighten retry caps and drop redundant review loops.**
   - Lower `check` `max` from `3` to `2`, and `review` `max` from `2` to `1` (or drop `review` completely on small home-project tasks where `check.sh` + your diff review at `approve` is enough). If an agent fails twice on the same test failure, a 3rd blind retry with a bloated context rarely fixes it—escalating to you (or terminal takeover) is faster and cheaper.
6. **Invest 5 minutes in a crisp `CLAUDE.md` / `AGENTS.md` + deterministic `.workstream/check.sh`.**
   - Every fresh agent session reads your repo instructions. A concise 40-line project map (directory layout, test command, lint command, conventions) saves dozens of exploratory `grep`/`glob`/`read` tool calls per step.
   - Deterministic shell checks (typecheck, linter, unit tests) cost **$0.00** and catch far more real regressions per dollar than an Opus reviewer.
7. **Be conservative with Yolo mode.**
   - Every handoff in Yolo mode launches a fresh read-only agent session, and every `revise` decision resets all check/review loop counters (`yolo.go:162`). Only enable Yolo on workflows that have explicit `budget_usd` caps and low `max` values.
8. **Scope reviews to diffs, not whole repos.**
   - Replace whole-repo 3-agent `repo-review` runs with a single-agent review scoped to `git diff main...HEAD` or a specific folder you actually plan to touch this week.

### Quality Tips (Better Results, Not Just Lower Cost)

- **Write explicit "do not fail for" criteria in verdict steps:** `add-feature.yaml`'s `review` prompt already does this well—copy that discipline to any custom reviewer so fresh-eyes loops don't nitpick endlessly.
- **Have planning steps specify exact file paths and test cases in `.workstream/plan.md`:** Editing 2 lines of the plan at the handoff is the highest-leverage quality control in the entire tool.
- **Use `permissions: read` consistently on reviewers and planners** (fix `add-feature.yaml` and `idea-to-project.yaml`) so review steps never accidentally modify code or spend turns running redundant full test suites.

---

## 6. Tweaks to Make Workstream Better for Limited Time & Budget

Beyond raw token savings, four workflow/UX adjustments would make Workstream noticeably better for evening/weekend home projects:

1. **A "Lean Solo" mode by default:** Most home projects are pushed straight to `main` (or kept local) by one person. Offer a lightweight built-in workflow (`quick-task`: Build → Check → Approve diff → Shell commit/push) alongside the full multi-gate `add-feature`, so you reach for Workstream even on 30-minute tasks without paying 5-agent ceremony.
2. **Pre-flight cost & risk visibility on the Start screen:** Before clicking **Start**, show a one-line reality check: *"5 agent steps · 2 Opus · up to 12 retries · No budget cap set"*, with a 1-click **Economy / Balanced / Thorough** tier switcher and an inline **Run budget ($)** box.
3. **Zero-friction cleanup & worktree bootstrapping:** Let a solo user click **Discard & Delete** on a failed dirty run without touching a terminal, optionally delete its `workstream/*` branch, and auto-bootstrap `.env` / cached deps into new worktrees so runs start working immediately instead of fighting missing local files.
4. **Spend awareness over time:** A compact spend summary on `RunsPage` (*Today / 7d / 30d*, plus per-repo totals and rolled-up `foreach` costs) keeps personal API bills and subscription quotas visible without having to open provider dashboards.

---

## 7. Planning Feature List

The features below are organised for direct use in planning/backlog triage, ordered by return on investment for a single user on limited time and budget.

### P0 — Cost Guardrails & Visibility (Highest ROI)

#### 1. Run-Level & Global Budget Caps (with Pi Enforcement)
- **Addresses:** Missing global/run spend limits; Pi silently ignoring `budget_usd`.
- **Proposal:**
  - Add `default_step_budget_usd` and `default_run_budget_usd` to `config.Config`, plus an optional run budget override on `StartPage`.
  - Track cumulative run spend (including `foreach` child runs) in `engine.Engine`; stop launching new steps/retries and pause/fail cleanly with a clear "Run budget reached ($X / $Y)" status when exceeded (allowing the user to raise the cap and continue).
  - Enforce `req.BudgetUSD` inside `internal/harness/pi.go` by cancelling the step context once `s.cost >= req.BudgetUSD` and returning a clear budget-exceeded error.
- **Files:** `internal/config/config.go`, `internal/engine/engine.go`, `internal/harness/pi.go`, `web/src/pages/Settings.tsx`, `web/src/pages/Start.tsx`, `web/src/pages/Run.tsx`.
- **Effort:** Medium (~1 day).

#### 2. Model-Tier Presets ("Economy / Balanced / Thorough") & Claude Model Mapping
- **Addresses:** Hardcoded `opus` steps in workflows; `LaunchAgent` flattening all steps to a single model; `pi_models` existing only for Pi.
- **Proposal:**
  - Generalise `pi_models` into per-harness tier mapping (works for both Claude and Pi), so a user can map `opus → sonnet` or `sonnet → haiku` globally or per-run without editing YAML.
  - Add a 1-click preset on `StartPage`: **Economy** (`opus→sonnet`, `sonnet→haiku`, `effort: low/medium`), **Balanced** (`opus→sonnet`, `effort: medium`), **Workflow default**.
- **Files:** `internal/config/config.go`, `internal/harness/claude.go`, `internal/harness/pi.go`, `internal/engine/engine.go`, `web/src/pages/Start.tsx`, `web/src/pages/Settings.tsx`.
- **Effort:** Medium (~1 day).

#### 3. Token & Prompt-Cache Observability + Foreach Cost Rollup
- **Addresses:** Blindness to input/output/cache token breakdown; `foreach` parent runs showing `$0.00`.
- **Proposal:**
  - Parse `input_tokens`, `output_tokens`, `cache_read_input_tokens`, and `cache_creation_input_tokens` from Claude (`claude.go`) and Pi (`pi.go`) JSON streams and store them on `engine.Attempt`.
  - Display per-step token breakdown and cache-hit percentage on `Run.tsx` (e.g. `42k in (88% cached) · 3.1k out · $0.14`).
  - Roll up `foreach` child run costs into `Summary.CostUSD` and `RunView` total cost.
- **Files:** `internal/harness/harness.go`, `internal/harness/claude.go`, `internal/harness/pi.go`, `internal/engine/run.go`, `web/src/pages/Run.tsx`, `web/src/pages/Runs.tsx`.
- **Effort:** Small–Medium (~0.5–1 day).

#### 4. Pre-Run Complexity/Cost Preview & Spend Summary Bar
- **Addresses:** No warning before launching an expensive workflow; no aggregate spend visibility.
- **Proposal:**
  - On `StartPage`, compute and show a compact pre-flight badge from the workflow graph: agent step count, model mix (highlighting `opus` steps), worst-case retry count, and a warning when no budget cap is set.
  - On `RunsPage`, add a compact top bar showing spend for Today / Last 7 days / Last 30 days (computed from existing `Summary` records, no new DB needed).
- **Files:** `web/src/pages/Start.tsx`, `web/src/pages/Runs.tsx`.
- **Effort:** Small (~0.5 day).

---

### P1 — Reliability & Sharp-Edge Fixes

#### 5. Harden Yolo Mode (JSON Extraction, Dedicated Model & Safety Guardrails)
- **Addresses:** `parseYoloDecision` failing on Markdown fences; Yolo burning expensive models and resetting loop counters; Yolo potentially selecting `push to main`.
- **Proposal:**
  - Strip Markdown code fences and extract the JSON object cleanly in `parseYoloDecision` (sharing logic with `server.go`'s `fenced()`).
  - Add a `yolo_model` setting (defaulting to a fast/balanced tier like `sonnet`) and cap total loop resets across a run.
  - Support an optional `yolo_disallow` (or safe default) on handoff fields so unattended Yolo runs keep commits local instead of pushing straight to `main` unless explicitly permitted.
- **Files:** `internal/engine/yolo.go`, `internal/engine/yolo_test.go`, `internal/config/config.go`, `internal/workflow/workflow.go`.
- **Effort:** Small–Medium (~0.5 day).

#### 6. Bound Nested `on_fail` Loop Multiplication
- **Addresses:** `check` resetting `Loops = 0` on pass, causing `review → build → check` to multiply into 12+ build attempts.
- **Proposal:**
  - Track cumulative `TotalAttempts` per step (or add `max_attempts` on `Step` / `max_retries` on `Workflow`) that is *not* cleared when an intermediate check passes.
  - Surface remaining retries clearly on `Run.tsx` so the user knows when a loop is close to giving up.
- **Files:** `internal/engine/engine.go`, `internal/engine/run.go`, `internal/workflow/workflow.go`, `web/src/pages/Run.tsx`.
- **Effort:** Small (~0.5 day).

#### 7. Fix Pi `read` Permission Mode Parity
- **Addresses:** Pi `read` mode stripping `bash` and web tools, breaking `review`, `repo-review`, and `research` on Pi.
- **Proposal:**
  - Allow read-only inspection on Pi (either via a read-only tool extension / wrapper for safe `git status/diff/log/show` or configurable `pi_read_tools` in Settings) and document Pi permission semantics accurately in `docs/SPEC.md` and Settings UI.
- **Files:** `internal/harness/pi.go`, `internal/config/config.go`, `web/src/pages/Settings.tsx`, `docs/SPEC.md`.
- **Effort:** Medium (~1 day).

#### 8. One-Click Force-Delete for Dirty Worktrees, Branch Pruning & Child Cleanup
- **Addresses:** UI refusing to delete failed runs with uncommitted edits; accumulating `workstream/*` branches; orphaned `foreach` child runs.
- **Proposal:**
  - When `Delete` encounters uncommitted worktree changes, prompt in the UI with **"Discard uncommitted changes & delete"** (`git worktree remove --force`), plus an optional checkbox **"Also delete local branch `workstream/...`"** (only if unmerged warning is shown or already merged).
  - Offer cascade deletion of finished child runs when deleting a `foreach` parent run.
- **Files:** `internal/workspace/workspace.go`, `internal/engine/engine.go`, `internal/server/server.go`, `web/src/pages/Run.tsx`.
- **Effort:** Small–Medium (~0.5–1 day).

---

### P2 — Solo-Dev Ergonomics & Home-Project Polish

#### 9. Worktree Bootstrap Hook (`.workstream/setup.sh` / Copy-Symlink Rules)
- **Addresses:** Fresh worktrees missing `.env`, `node_modules`, `.venv`, wasting agent turns and tokens.
- **Proposal:**
  - After `git worktree add`, automatically run `.workstream/worktree-setup.sh` if present in the repo (passing `MAIN_REPO` and `WORKTREE` env vars), and/or support a per-project/global list of files to copy (`.env`, `.env.local`) or symlink.
- **Files:** `internal/workspace/workspace.go`, `internal/server/server.go`, `internal/config/config.go`, `docs/SPEC.md`.
- **Effort:** Small–Medium (~0.5–1 day).

#### 10. Cache-Aware Handoff Resume ("Fresh vs. Resume Session")
- **Addresses:** Paying full uncached re-ingestion of 50k–150k token transcripts when resuming `session: plan` hours after a human handoff.
- **Proposal:**
  - Record the previous attempt's `FinishedAt` timestamp. When a step with `session:` starts after a handoff and >5 minutes have elapsed (or via a toggle right on the handoff **Approve** bar: *"Continue prior session"* vs. *"Start fresh from files (cheaper)"*), default to or offer a fresh session seeded with the handover summary and artifact files.
- **Files:** `internal/engine/engine.go`, `internal/engine/prompt.go`, `web/src/pages/Run.tsx`.
- **Effort:** Small–Medium (~0.5 day).

#### 11. Lean Solo Starter Workflows & Deterministic Git Delivery (in `workstream-workflows`)
- **Addresses:** Heavyweight 5-agent starter workflows; LLM-driven `commit` and `pull-request` steps; Opus overuse.
- **Proposal:**
  - Add `quick-task.yaml` (Plan+Build in one Sonnet step → Shell check `max: 2` → Approve diff → Shell commit/push) and `diff-review.yaml` (single-pass Sonnet review of `git diff main...HEAD`).
  - Refactor `add-feature.yaml`, `fix-bug.yaml`, `idea-to-project.yaml`, and `repo-review.yaml` to:
    - Replace `commit` / `pull-request` agent steps with shell steps (using `.workstream/commit-msg.txt` written by `build` or a tiny Haiku call).
    - Drop `session:` across human handoffs where an artifact file exists.
    - Fix `review` steps to `permissions: read` and default to `sonnet` (with explicit `effort` and `budget_usd` defaults).
  - Refactor `meal-planning.yaml` to `haiku` (`days`) + `sonnet` (`plan`) and remove the redundant Opus `review` loop.
- **Files:** `../workstream-workflows/workflows/*.yaml` (separate repo).
- **Effort:** Small (~0.5 day).

#### 12. Run Search/Filter, Quick Re-Run Overrides & Ad-Hoc "Quick Run"
- **Addresses:** Growing `RunsPage` history; friction of authoring YAML for semi-structured tasks.
- **Proposal:**
  - Add instant filter/search on `RunsPage` (by text, repo, status, category) and bulk-delete for old finished runs.
  - Allow changing `model`, `effort`, or `budget_usd` directly in the **Retry / Continue** modal when a step fails.
  - Add a built-in **"Quick task"** button (no YAML needed) that runs a configurable 3-step template (Agent → optional Shell check → Diff handoff).
- **Files:** `web/src/pages/Runs.tsx`, `web/src/pages/Run.tsx`, `web/src/pages/Start.tsx`, `internal/server/server.go`.
- **Effort:** Medium (~1–1.5 days).

#### 13. Configurable Categories & Builder Drafter Model Setting
- **Addresses:** Hardcoded 7-item category list; Builder `draft` hardcoding `Model: "sonnet"` without budget/timeout control.
- **Proposal:**
  - Allow user-defined categories in `config.Config` (falling back to sensible defaults) or freeform tag filtering.
  - Let `server.go`'s `draft` endpoint respect a configured builder/default model and enforce a sensible timeout and `budget_usd` cap.
- **Files:** `internal/config/config.go`, `internal/workflow/workflow.go`, `internal/server/server.go`, `web/src/lib/category.ts`, `web/src/pages/Settings.tsx`.
- **Effort:** Small (~0.5 day).
