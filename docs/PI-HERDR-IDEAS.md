# Workstream + Pi + Herdr Integration Ideas

Notes and feature proposals for making **Workstream**, **Pi**, and **Herdr** (`herdr-app` + `hc`) work seamlessly together.

**Status, December 2026.** Crossed-off items are built, and `SPEC.md` describes how they work. Each remaining item is marked *waiting* (a good idea that needs evidence from real use first), *cut* (not needed) or *rejected*.

## State of the codebase before this work

- **Workstream (`internal/harness/`, `internal/server/herdr_run.go`, `internal/engine/watch.go`, `docs/SPEC.md`):**
  - Only Claude Code is a built-in harness (`internal/harness/claude.go`). Everything else runs through `harness.Command`, with Pi suggested as `["pi", "-p"]` in `web/src/pages/Settings.tsx`.
  - As noted in `docs/SPEC.md` (`#### Pi`), `pi -p` loses streaming tool calls, cost/token usage, `model`/`effort`, read-only `permissions`, session resume/fork, and **Take over in terminal** (`internal/server/server.go` currently hardcodes `claude --resume <id>`).
  - Live process-tree inspection (`internal/engine/processes.go`, `docs/DEBUGGING.md`) supports debugging stuck attempts.
  - Herdr integration opens a `Workstream · <title> (<id>)` space via `herdr-app do` and runs read-only `workstream watch-step` panes (two per tab), while steps still run as Workstream child processes.
  - Workstream has no CLI subcommands beyond starting the server, `validate`, and the hidden `watch-step`, so interactive Pi sessions or Herdr panes cannot drive Workstream without curling `127.0.0.1:4400/api/...`.
- **Pi:** Supports `--mode json` (structured JSONL event stream with session header, tool calls, usage/cost, and `stopReason`), `--mode rpc` (bidirectional steering, follow-ups, and abort), `--session` / `--fork`, `--tools read,grep,find,ls`, and an extension API (`registerTool`, `registerCommand`, `setStatus`, `setWidget`, `ctx.ui`, lifecycle hooks).
- **Herdr (`herdr-app` + `hc`):** `herdr-app` manages spaces, tabs, panes, and GPUI mods (`~/.config/herdr-app/mods`, exposing `exec`, `hc`, `notify`, `openOverlay`, `readTextFile`), while `hc` runs persistent interactive terminals with `hc run`, `hc send`, `hc read`, `hc wait`, `hc label`, and `$HC_TERMINAL_ID`.

---

## 1. Workstream features (core app)

### A. ~~Built-in Pi harness (`internal/harness/pi.go`)~~ ✅

Promote Pi from a suggested `Command` preset to a first-class built-in harness alongside `claude`:

- ~~Run `pi --mode json --session <path>` (or capture the session ID/file from the JSON session header) with `--append-system-prompt` so Pi's default coding prompt, skills, and `AGENTS.md` stay intact.~~
- ~~Map Workstream step settings cleanly:~~
  - ~~`permissions: read` → `--tools read,grep,find,ls` for true read-only review/research steps.~~
  - ~~`effort` → `--thinking <level>` (or `<model>:<level>`).~~
  - ~~`model` → optional provider/alias map in `config.yaml` (for example mapping `opus`/`sonnet`/`haiku` to configured provider IDs), falling back to Pi's own default when unmapped or empty.~~
  - ~~`SessionID` / `Fork` → `--session <path>` and `--fork` (or copying the JSONL session file before resuming) so **Continue**, **Revise**, **Answer**, and **Check loops** resume the actual Pi session instead of resending a transcript.~~
- ~~Parse JSONL events (`message_update`, `tool_execution_start/update/end`, `message_end`) into Workstream `harness.Event` records (tool calls, diffs/details, streaming text, cumulative cost/tokens).~~ Messages are recorded whole, not token by token.
- ~~Check the final assistant message's `stopReason` (`error` / `aborted`) even when `pi --mode json` exits `0`, failing the step cleanly with the provider error.~~
- Add a **`pi_extensions`** (or `--no-extensions` / allowlist) setting mirroring `claude_hooks`, preventing interactive-only extensions (such as `ask_user_question` or approval prompts) from stalling unattended steps while still allowing safe extensions (such as `context-mode` or `pi-web-access`). *Cut: in JSON mode Pi tells extensions there is no UI, so the ask-user extension removes its own tool and nothing stalls.*

### B. ~~Harness-aware "Take over in terminal" (Pi + Herdr)~~ ✅

`internal/server/server.go` currently hardcodes `["claude", "--resume", in.Session]`.

- ~~Persist the harness name and session handle (UUID for Claude, session file path/ID for Pi) on each attempt.~~
- ~~Add a `TakeOverArgv(session string) []string` method per harness:~~
  - ~~Claude: `["claude", "--resume", id]`~~
  - ~~Pi: `["pi", "--session", sessionPath]`~~
- ~~When Terminal is **Herdr**, open the takeover tab inside the run's `Workstream · …` space labeled `Take over · <step>`.~~
- ~~Offer a **"Continue from interactive session"** action in Workstream once the human finishes typing in Pi—since Pi appends directly to the same JSONL session file, Workstream can resume the workflow right from where the interactive session left off.~~ The existing **Continue** button does this.

### C. Live steering and mid-step pause via Pi RPC mode

*Waiting. Worth building if Pi steps are often cancelled and continued just to redirect them.*

Currently, intervention only happens after a step fails, asks a question, or reaches a handoff.

- Add an optional **RPC driver** for Pi (`pi --mode rpc`) so Workstream can:
  - **Steer a running step** from the web UI, CLI, or Herdr without killing and restarting the attempt (`steer` / `follow_up` RPC commands).
  - **Gracefully abort** (`abort`) while keeping partial output and session state intact.
  - Surface **extension UI requests** (like `ask_user_question` or permission confirmations) as Workstream's native orange **"Needs you"** question UI instead of stalling, covering `docs/SPEC.md` §11 (*live permission prompts in the UI*).

### D. Optional `hc`-backed live steps (watchable and interactive in Herdr)

*Rejected. It moves the process out of Workstream, which loses group cancel, timeouts, process diagnostics and reliable completion.*

`watch-step` mirrors JSONL events read-only into Herdr panes, whereas `hc` runs persistent interactive terminals that can be watched, steered, and attached to at any time.

- Keep `watch-step` as the lightweight default, and add an opt-in mode (per-setting or per-step `interactive: true` / `herdr_mode: live`) where Workstream starts steps via:
  ```sh
  hc run --bg --name <run>-<step> --cwd <workspace> \
    --label workstream_run=<id> --label workstream_step=<step> ...
  ```
  and attaches them into the run's Herdr space.
- Users see the real Pi TUI inside Herdr, can click into the pane and type at any moment, and Workstream tracks completion via the Pi session file / `hc wait` / a completion hook.
- `hc label` metadata (`workstream.run`, `workstream.step`, `workstream.status`) lets Herdr's agents list and mods group and filter workflow terminals.

### E. ~~Workstream CLI and richer `watch-step` status in Herdr~~ ✅

Add a CLI wrapper over the local HTTP API (`http://127.0.0.1:4400`, honoring `$WORKSTREAM_URL`) for agents, shell scripts, and Herdr mods:

- ~~`workstream runs [--needs-you] [--json]`~~
- ~~`workstream start <workflow> [--repo .] [--harness pi] [--input k=v]`~~
- ~~`workstream show <run> [--step <id>]`~~ Shows every step, without `--step`.
- ~~`workstream approve|revise|answer|cancel <run> <step> [message]`~~ `cancel` stops the whole run.
- `workstream events <run>` (SSE stream as JSONL) *Cut: `curl -N` on `/api/events` already gives a stream.*

Enhance `watch-step` for Herdr:

- ~~When a step enters `waiting` (handoff or question), print a clear orange ANSI banner with the question/handoff summary and the one-line CLI command or URL to resolve it right from Herdr.~~
- Automatically update Herdr pane/tab titles with status glyphs (`●` running, `◆` needs you, `✓` done, `✕` failed) via `herdr-app do pane.rename` / `tab.rename`. *Cut: notifications already say when a run needs you, and the banner says what to do.*

### F. Structured handoff and step-control endpoints

*Waiting. Worth building if Pi steps are seen failing to give a verdict, or guessing when they should ask.*

Today Workstream relies on `VERDICT: PASS|FAIL` and question conventions parsed from plain text (`internal/engine/prompt.go`).

- When Workstream spawns a Pi step, inject `WORKSTREAM_URL`, `WORKSTREAM_RUN_ID`, `WORKSTREAM_STEP_ID`, `WORKSTREAM_ATTEMPT`, and a per-attempt bearer token (`WORKSTREAM_TOKEN`) into `req.Env`.
- Expose focused local endpoints (`POST /api/internal/step-signal` for `ask_question`, `set_verdict`, `emit_artifact`, `progress`) so a bundled Pi extension can expose **typed tools** for questions, verdicts, and artifacts.

---

## 2. Pi extensions

### Extension 1: ~~`pi-workstream` (Drive Workstream from any interactive Pi session)~~ ✅

For working interactively in Pi inside Herdr while launching, monitoring, debugging, or unblocking Workstream runs without leaving the terminal:

- **LLM tools (`pi.registerTool`):**
  - ~~`workstream_list_workflows` / `workstream_list_runs` (filterable by `needs_you`, active, current repo).~~ Built as `workstream_runs`, which filters by `needs_you` only. It does not list workflows.
  - ~~`workstream_start_run` — start a workflow against the current repo/branch or a new workspace with chosen inputs and harness (`pi` / `claude`).~~ Built as `workstream_start`. It cannot start a workflow that makes a new project.
  - ~~`workstream_inspect_run` — inspect step statuses, recent events, diffs/artifacts, and live process trees (`GET /api/runs/{id}/.../processes`) to diagnose stalls.~~ Built as `workstream_show`: step statuses and what a waiting step asks. Events, diffs and process trees stay on the page.
  - ~~`workstream_resolve` — approve/revise a handoff or answer an agent's question (gated by `ctx.ui` confirmation or explicit user instruction).~~ Always confirmed.
  - `workstream_draft_workflow` / `workstream_validate` — draft or validate workflow YAML using Workstream's `/api/authoring` and `/api/validate` endpoints directly inside Pi. *Cut: Pi can already run `workstream validate`.*
- **Slash commands (`pi.registerCommand`):**
  - ~~`/ws` — interactive picker of runs (orange **"Needs you"** items first) to view summaries, approve/revise/answer inline via `ctx.ui`, or jump straight to the run's Herdr space (`herdr-app do space.select`) or browser URL.~~ Opens the browser page, not the Herdr space.
  - `/ws-run <workflow>` — quick-launch a workflow for the current git repo, optionally focusing its Herdr space. *Cut: the start tool does it.*
  - `/ws-takeover <run> [step]` — open a Pi step's session file directly in the current Pi instance or in a new Herdr tab. *Cut: the button on the page does it.*
- **Ambient status bar (`ctx.ui.setStatus` / `setWidget`):**
  - ~~Subscribes to Workstream's SSE stream when the server is reachable and renders a compact footer badge such as `WS: 2 active · 1 needs you` (in orange) so handoffs are visible from any Pi session.~~ Built, checking every 15 seconds instead of subscribing.

### Extension 2: `pi-workstream-step` (Auto-loaded inside Workstream-managed Pi steps)

*Waiting, with 1F.*

Activates only when `WORKSTREAM_RUN_ID` is present in `process.env` (zero overhead in normal Pi sessions):

- **Structured step tools:**
  - `workstream_ask_human(question, options?, context?)` — posts to Workstream, transitions the step to `waiting` cleanly, and ends the turn instead of guessing.
  - `workstream_verdict(pass, summary, issues?)` — replaces fragile `VERDICT: PASS/FAIL` text matching with structured output.
  - `workstream_report_artifact(path, label)` / `workstream_progress(status)` — pins key files to the Workstream Run UI and updates the Herdr pane title.
- **Unattended safety guard:**
  - Intercepts interactive-only tools/UI calls (such as `ask_user_question`) when running unattended and either bridges them to Workstream's `waiting` question flow or fails fast with guidance to decide autonomously or call `workstream_ask_human`.
  - Injects structured run/attempt context (parent run, attempt reason, previous failure summary) via `before_agent_start`.

### Extension 3: `pi-herdr` (Bridge Pi and Herdr panes, spaces, and terminals)

*Rejected. Pi can already run `hc` and `herdr-app` from its shell, so a wrapper adds upkeep, not ability.*

Useful standalone and amplifies Workstream + Pi inside Herdr (detects `$HC_TERMINAL_ID` and `herdr-app`):

- **Pane & terminal tools:**
  - Register `herdr_ls`, `herdr_read_terminal`, `herdr_open_pane`, `herdr_focus_space`, and `herdr_notify` backed by `hc` and `herdr-app do` so Pi does not burn shell turns discovering pane IDs.
  - `/herdr-split` and `/herdr-watch` — split the current Herdr pane to tail a Workstream run, open a diff/test runner, or launch a sibling Pi session in the same git worktree.
- **Live Herdr pane chrome from Pi lifecycle hooks:**
  - On `agent_start`, `tool_execution_start`, `agent_end`, and interactive prompts, update the current Herdr pane name or `hc label` (`state=working|waiting|idle`, current tool/task) and send a `herdr-app` notification when a long turn finishes while unfocused.
- **Promote subagents/steps into Herdr tabs:**
  - Command/tool to promote a long-running or stuck `pi-subagents` child or Workstream step into a visible Herdr tab (`herdr-app do tab.new`) pointing at its Pi session file for live inspection and steering.

---

## 3. Herdr mod (`workstream` mod)

*Waiting. Decide after using the command line and the Pi extension for a while.*

Herdr supports TypeScript/GPUI mods in `~/.config/herdr-app/mods` (with `exec`, `hc`, `notify`, `openOverlay`, and `tab.new --mod`). A lightweight **`workstream` Herdr mod** (potentially living in this repo under `herdr-mod/` or installed via `workstream install-herdr-mod`) turns Herdr into a native cockpit for Workstream + Pi:

- **Workspace status pill:** Polls or streams `127.0.0.1:4400/api/runs` and shows an orange **"Needs you (N)"** badge directly in Herdr's workspace chrome.
- **One-keystroke handoff overlay (`mod.open`):** Shows the waiting step's summary, diff, or question inside Herdr so you can **Approve**, **Revise**, or **Answer** without switching to a browser.
- **Space navigation & Pi takeover:** Clicking a run focuses its `Workstream · …` space; clicking **"Take over in Pi"** opens a tab in that space running `pi --session <file>`.

---

## Recommended build order

1. ~~**Built-in Pi harness (`internal/harness/pi.go`) + harness-aware Take Over** — removes every limitation listed under *"Not supported"* in `docs/SPEC.md` and enables resume, fork, read-only permissions, streaming tool/cost output, and Pi takeover in Herdr.~~ ✅
2. ~~**Workstream CLI subcommands + `pi-workstream` extension** — lets you launch, watch, debug, and approve runs straight from Pi, while updating Herdr pane titles and banners in `watch-step`.~~ ✅ Pane titles were cut.
3. **`pi-workstream-step` extension + internal step-signal endpoint (or Pi RPC steering)** — makes unattended Pi steps reliable (no stalled interactive extensions, typed questions/verdicts, mid-step steering). *Waiting.*
4. **`pi-herdr` extension + optional `workstream` Herdr mod** — brings orange "Needs you" badges, inline handoff resolution, and one-click Pi takeover directly into Herdr. *`pi-herdr` rejected, the mod waiting.*
