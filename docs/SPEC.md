# Workstream: project specification

Status: MVP specification, written 2026-12-19 before the build. Decisions marked **(call)** were made without asking Adam; change any of them by saying so.

## 1. Purpose

Workstream is a local web application for building and running agentic workflows. A workflow is a graph of steps run by Claude Code (or another command-line harness), shell commands, and people. The places where work passes from an agent to a person are first-class: they are called **handoffs**.

It exists to make two things cheap:

1. **Repeat a task.** Describe it once in YAML, then run it again with different inputs.
2. **Grow an idea.** Start with a sentence and finish with a working project, stepping in only at the points where a person's judgement matters.

Workflows live in their own git repository, separate from the app, and are pulled in from there. The one exception is the built-in workflow that [changes Workstream itself](#improving-workstream).

### Success criteria

| # | The MVP is done when |
|---|---|
| S1 | One command starts the app, and one page shows everything that needs the user |
| S2 | A workflow can be built and edited visually, or as YAML, without losing comments |
| S3 | Workflows are loaded from a separate git repo that can be added, synced, edited and pushed from the app |
| S4 | A run executes real Claude Code sessions, streams what they do, and stops at handoffs |
| S5 | At a handoff the user can read and edit the work, approve it, or send it back with feedback |
| S6 | An agent that is truly blocked can ask a question and carry on in the same session |
| S7 | Automatic check loops work: tests fail, the agent gets the output, it fixes, tests rerun |
| S8 | Runs survive a server restart |
| S9 | A shipped "idea to project" workflow turns a sentence into a working project |
| S10 | Another harness can be added through configuration alone |

### Non-goals for the MVP

Multi-user or remote access, authentication, webhook triggers, cloud execution, and Windows.

### Anti-goals

- Interrupting the user for things an agent could decide.
- Hiding what an agent did. Every command and file change must be inspectable.
- Locking work in. Runs are plain files, workflows are plain YAML, and any session can be opened in a terminal.

## 2. Approaches considered

| Approach | For | Against |
|---|---|---|
| **A. Go server driving harness CLIs as subprocesses, with an embedded React UI (chosen)** | One binary. Uses the existing Claude login and config. Any CLI can be a harness. Good process control | Depends on CLI output formats |
| B. Node server on the Claude Agent SDK | Richer in-process control, including live permission prompts | Claude only; other harnesses become second class |
| C. Terminal app on top of tmux | Very light; real interactive sessions | Poor for building graphs, reading documents and reviewing diffs; scraping terminals is fragile |

Storage is plain files rather than SQLite **(call)**: volumes are tiny, files can be inspected, and no driver is needed.

## 3. Concepts

| Term | Meaning |
|---|---|
| Source | A git repo (cloned from a URL) or local directory holding `workflows/*.yaml` |
| Workflow | One YAML file: inputs, workspace type and steps |
| Step | A node in the graph. Type `agent`, `shell`, `handoff` or `foreach` |
| Run | One execution of a workflow. It keeps a copy of the workflow as it was at launch |
| Attempt | One go at a step. Feedback, answers and check loops create more attempts |
| Workspace | The directory a run works in |
| Harness | The program that runs an agent step |

## 4. Workflow format

```yaml
name: Add a feature
description: Plan, build, check and review a change to an existing repo.
category: programming
tags: [code]

inputs:
  - id: feature
    label: What should it do?
    type: text            # string | text | select | boolean | number
    required: true
  - id: check
    label: Check command
    default: npm test

context:                  # optional files given to every agent step
  - ~/notes/house-style.md

workspace: repo           # new | repo | scratch

defaults:                 # any agent step setting
  model: sonnet
  permissions: auto

steps:
  - id: plan
    name: Plan the change
    type: agent
    prompt: |
      Write docs/plan.md for this feature: {{inputs.feature}}
    produces: [docs/plan.md]

  - id: approve
    name: Approve the plan
    type: handoff
    message: Is this the right change?
    revise: plan

  - id: build
    type: agent
    session: plan
    prompt: Implement the plan.

  - id: test
    type: shell
    run: eval "$INPUT_CHECK"
    on_fail: { retry: build, max: 3 }
```

### Rules

- **Category.** Optional `category` metadata is one of `wellness`, `gaming`, `programming`, `work`, `life advice`, `brainstorming` or `problem solving`. The app groups workflows within each source, and runs within each status section, under a stable coloured, text-labelled heading for each category, and includes the category in workflow search. Groups follow the order above, with uncategorised items last. Omitting it leaves the workflow and its runs uncategorised, as does an invalid value in a workflow that needs fixing. A section with no categorised items has no category headings. A run inherits the category from its workflow snapshot, so later edits to the source workflow do not recategorise its history.
- **Context.** Optional `context` is a list of text files, each a full path or starting with `~/`, holding what agent steps should know, such as facts about the owner or house rules **(call)**: they are named in the workflow, not in Settings. They are read when a run starts, so later edits reach new runs only, and the run keeps the text in its record. A run does not start if one is missing, is not a regular UTF-8 file, or they exceed 256 KiB together. Every agent step's new conversation begins with them; a resumed conversation already has them. Shell steps and Yolo decision agents are not given them, though decisions see work that may draw on them. A child run uses its own workflow's list. A `review_by: YYYY-MM-DD` in a file's front matter that has passed adds a notice to each agent attempt. The files go to the step's model provider, so a workflow with private context should name `harness` on its steps.
- **Per-step context.** An agent step may also declare its own `context`, `do_not_load` and `handover`. Omitting `context` inherits the workflow's `context` unchanged. Setting `context` replaces it for that step (`context: []` sends none) and may mix factory paths (full path or `~/`, snapshotted at launch and kept separate from workflow-level `context`) with workspace-relative paths (read immediately before the step starts, capped at 256 KiB together, rejecting empty paths, `..` escaping the workspace and paths inside `.git/`). Step-scoped context tags each file with `kind="reference"` or `kind="working"`, and overdue `review_by` notices are emitted only for that step's factory files. `do_not_load` lists paths the prompt tells the agent not to load or read. `handover` is `auto` (default) or `none` (inherited from `defaults`); `none` suppresses automatic `<handover>` blocks while leaving explicit `{{steps.<id>.output}}` templating intact.
- **Scaffolding.** Optional top-level `scaffold` names a template directory (source-relative, full path or `~/`) copied into the run workspace before the initial snapshot, so diffs show only subsequent edits. `.git/` directories and symlinks are skipped or rejected, and `repo` workspaces refuse collisions without partial writes. The source path is recorded on the run.
- **Contracts and check files.** An agent step may set a workspace-relative `contract` path (mutually exclusive with `prompt`) to load a stage markdown contract at attempt start; its `Do NOT load:` entries are merged into `do_not_load`, while backticked `## Inputs` paths are parsed without auto-inlining. Agent and shell steps may set a workspace-relative `check_file` (mutually exclusive with `verdict: true`) whose first non-empty line must be `pass`, `fail` or `fail: <reason>` (case-insensitive). Each attempt must write its own: a file unchanged since the attempt began counts as missing, so an old `pass` cannot stand in for a new verdict. Missing or malformed check files fail the step; `fail` triggers `on_fail` with `<reason>` carried to the target step.
- **Pre-flight input checks.** Before invoking a harness for an agent step, Workstream checks every declared workspace-relative working input from `context` (ignoring factory paths validated at launch) and backticked paths under `## Inputs` in `contract`. Paths are resolved relative to the contract directory (for contract inputs) or workspace root (for `context`), deduplicated by resolved path, and inspected inside the workspace with `os.Root`. Missing files, zero-byte files, paths escaping the workspace or entering `.git/`, symlinks escaping the workspace, and directories without a trailing `/` (or missing/unreadable directories with a trailing `/`) fail the attempt immediately without launching the harness or escalating a ladder, as no model is at fault, emitting a single error event listing every problem with its path and source (`context` or `contract:<path>`). For richer deterministic checks (such as link checks, quote checks or frontmatter validation), use a `shell` step with `on_fail` before advancing. A contract or context file that cannot be read stops the attempt in the same way.
- **Order.** `needs` lists the steps that must finish first. If omitted, a step follows the one above it. `needs: []` starts immediately. Steps whose needs are met run in parallel.
- **Passing work on.** An agent step automatically receives the final message of each step it directly follows, looking through handoffs and skipped steps, unless `handover: none` is set on the step or in `defaults`. `{{steps.<id>.output}}` reaches further back.
- **Templates.** `{{inputs.x}}`, `{{steps.x.output}}`, `{{steps.x.fields.y}}`, `{{workspace}}`. An unknown reference is a validation error.
- **No templates in shell steps.** Values arrive as environment variables (`INPUT_X`, `STEP_X_OUTPUT`, `STEP_X_FIELD_Y`). Splicing agent output into a shell command would be an injection hole. Workflow validation rejects duplicate exported variable names after normalising IDs.
- **Conditions.** `when: inputs.pr`, `when: inputs.kind == api` or `!=`. A false condition skips the step, and later steps carry on.
- **Context budget.** `context_budget`, on an agent step or in `defaults`, is the most estimated tokens the step may start with, counted as four bytes each. It covers Workstream's own instructions, context files, handover, and the prompt or contract. Over it, `budget_action: warn` (the default) adds a notice to the activity. `fail` stops the attempt before a model is called and lists the size of each part. Like the pre-flight checks, that neither climbs the ladder nor counts on the scoreboard, and Continue checks again. What an attempt is told about earlier ones, such as feedback or a failed agent's output, is recorded but not counted **(call)**: a budget should not block the fix for work already done.
- **Context record.** Each agent attempt, Yolo decisions aside, records the size of every part of what it was sent, adding up to the exact bytes of the prompt and Workstream's instructions. It also lists the files the agent opened with its read tool (Claude Code and Pi), and marks those that match `do_not_load`. If the step names workspace files in `context` or a contract's `## Inputs`, it also marks reads outside those, the contract, `produces` and `check_file`. These marks are for information and never fail a step. The run page shows it all in a **Context** tab.
- **Agent settings.** `harness`, `model`, `effort`, `permissions`, `timeout_minutes` (default 60), `budget_usd`, `integrations`, `handover`, `context_budget`, `budget_action`, `session`, `produces`, `verdict`.
- **`session: <step>`** continues a copy of an earlier step's conversation instead of starting fresh, provided the latest applicable session belongs to the same harness. Otherwise it receives the earlier output as context.
- **`produces`** lists files that must exist afterwards. A missing file fails the step. One that was already there and that the attempt left unchanged only gets a notice, as the step may rightly have found nothing to change.
- **`verdict: true`** makes an agent a judge. It must end with `VERDICT: PASS` or `VERDICT: FAIL`.
- **`on_fail`** sends a failure to an earlier agent step, which resumes with the failure output. Everything after it then reruns. After `max` loops (default 3) the step fails and waits for a person.
- **Handoffs** take `message`, `show` (files to display; defaults to files produced by the steps it follows), `fields` (a form) and `revise` (the agent step that receives "request changes" feedback).
- **For-each steps** (`type: foreach`) loop over a list and trigger another workflow for each item. They take `items` (a template that renders to a JSON array or newline-separated list; leading bullet markers are stripped), `workflow` (`source/name`, or `name` to look in the parent's source first), optional `title`, `with` (a map of child input id to template), and `parallel` (default false). Inside `title` and `with`, `{{item}}` and `{{index}}` (1-based) are available. Child runs are independent runs linked to their parent; if the child uses a `repo` workspace, it gets its own worktree of the parent's repo. The step waits for every child run to finish, including any handoffs they pause on, records a summary as its output, and fails if any child fails. Cancelling the parent cancels its active child runs. Nesting is limited to 5 levels.

### Permissions

| Value | Claude Code behaviour |
|---|---|
| `read` | Can read and search. Cannot change files |
| `edit` | File edits allowed. Commands follow the user's own allow rules |
| `auto` (default) | Claude Code's auto mode: routine work proceeds, risky actions are blocked |
| `full` | No checks. The UI marks these steps |

Pi enforces only `read`, and other commands enforce nothing. The start page names the `read` and `edit` steps that the chosen harness will not hold to their limits.

Nothing can answer a permission prompt in an unattended step, so anything that would prompt is denied and the denial is shown on the step.

## 5. Run behaviour

**Scheduled runs.** On the Start page the user can start now, pick one future date and time, or enter a 5-field cron expression (`minute hour day month weekday`) evaluated in the Workstream server's local time. Existing daily schedules are loaded as equivalent cron expressions without changing their next launch. Scheduling saves the launch options, not a copy of the workflow. A scheduled launch uses the workflow available at launch and always enables Yolo mode. Schedules survive restart; Workstream checks for due runs while it is running and starts at most one missed run per schedule when it comes back, rather than replaying every missed occurrence. A cron launch that falls due while the schedule's previous run is unfinished is skipped, and the schedule says so until its next launch. If a repeating new-project workflow finds its folder in use, it adds the launch date to the name (`-YYYY-MM-DD`, then `-YYYY-MM-DD-2` and so on); one-time and ordinary starts refuse instead. The Start page warns when a cron schedule has no spending cap. The Runs page shows the cron expression, next launch, the last run and any launch error or skip, and lets the user cancel future launches without stopping an already-started run.

**Yolo mode.** A user may opt in at launch or enable it on a running or waiting run. The persistent, one-way choice applies to active and subsequently launched descendant runs. An independent agent reviews each handoff and either approves with validated form values, requests revision where supported, or fails; it also answers agent questions. Decisions and rationale are recorded. Decision agents use read permissions where enforced by the harness, the run's agent selection, the usual concurrency and timeout controls, and a separate session. Settings may name a `decision_harness` and `decision_model`, used for every decision instead: a model alone uses the default harness, and a harness alone uses its default model. A decision is a JSON object, which may be wrapped in a Markdown fence or prose. Its prompt offers only the actions valid for the step. A reply that cannot be used (bad JSON, no comment, an invalid action or form values) is recorded as a failed attempt and asked for once more, with the problem; the retry does not count as a further decision. A deliberate failure and harness errors are not retried, except as the [model ladder](#model-ladder) allows. A second unusable reply, unavailable information, agent errors and more than three decisions per step fail rather than wait for a person. Yolo does not guarantee success or alter ordinary workflow permissions, and has cost and safety consequences. Normal runs retain their existing human handoffs.


Workflows containing a `foreach` step offer an optional launch harness/model override on Start. It replaces even pinned agent settings in the run and all descendants, is persisted separately from Continue, and is prefilled when starting from that run. Selecting a harness with a blank model uses the chosen harness's Settings/default model; a model without a selected harness selects the displayed default harness. With neither, workflow behavior is unchanged. Command harnesses receive a model only through `{{model}}` and may not enforce child permissions. Step-scoped Continue takes precedence over run-scoped Continue, then launch override, then workflow and Settings defaults. The `POST /runs` API accepts this pair as `launch_agent` and validates its harness before creating a workspace.

Step states: `pending`, `running`, `waiting`, `succeeded`, `failed`, `skipped`, `cancelled`.
A run is `running` if any step is running, else `waiting` if any step waits for a person, else `failed`, `cancelled` or `succeeded`.

- **Asking a person.** Agents are told to make reasonable decisions and record them. If truly blocked they end with `NEEDS HUMAN: <question>`. The step waits, and the answer resumes the same session.
- **Unsaved edits.** Approving or requesting changes on the page, by button or keyboard, first saves every unsaved edit made in the run's documents; a line by the buttons names them. If a save fails, the decision is not sent and the edit is kept. Edits survive switching between documents, steps and views of the run, but not leaving the run's page. While an editor is open, the run moving on does not change what is on screen.
- **Request changes.** The `revise` step resumes with the feedback; everything after it resets, and the run returns to the handoff.
- **Rerun.** Any finished step can be rerun, fresh or with extra instructions in the same session. Later steps reset.
- **Continue after a failure.** A stopped agent can continue with another harness or model. The choice is validated before anything resets and persists for later attempts of that step. An explicit run-wide option applies it to future agent attempts, including steps with their own workflow settings; running attempts and the source workflow do not change. A blank model after a harness switch means the target harness's default, not the previous harness's model.
- **Session ownership.** Every attempt records its effective harness and model. Resume and fork use only a session owned by the selected harness that still represents the latest work; switching back never revives a session from before intervening attempts. Old runs use this only when their workflow makes ownership unambiguous. Terminal takeover is offered for Claude and Pi sessions (attempts from before the harness was recorded count as Claude), and runs `claude --resume <id>` or `pi --session <id>` in the run's folder. The browser names the step and attempt, not the session, so the server always pairs a session with its own harness. Anything else, including a command named `pi`, records no session and has no takeover.
- **Cross-harness handover.** The new agent gets the whole original prompt, including context files, the follow-up and the last final output. If there is none, a bounded tail of recorded textual activity is used instead. Output and activity are labelled as history, not instructions, and the agent is told to inspect the existing workspace. A `session:` step also gets the output of the step whose conversation it was to continue. Conversation memory is not transferred, and permission enforcement can differ, especially for read-only steps. Attempts and event logs are preserved.
- **Restart.** When the server stops, running steps are marked interrupted and can be resumed. Persisted continuation choices survive the restart. Waiting handoffs are unaffected, including those in child runs: a restart does not cancel them. **Continue** on an interrupted, failed or cancelled for-each step keeps the children that succeeded, waits for those still active and starts the rest again. **Run again** cancels active children and starts every item.
- **Cancel.** The whole process group is stopped, so child processes do not linger.
- **Diagnosing a quiet step.** The activity view reports how long it has been since output was recorded, without claiming the step is stalled. An on-demand live process tree shows the running attempt's process and descendants, PIDs, elapsed times and command lines, refreshing while open. It is a bounded snapshot, not a historical record; it can be empty while a step waits for a slot, starts or finishes. PIDs are held only in memory, never persisted or reused after a restart. Process arguments may contain private information.
- **Sleep.** Steps hold a `caffeinate` assertion, so a Mac does not idle to sleep while one is working. Closing the lid still sleeps; the step carries on afterwards.
- **Harnesses without resumable sessions** use the same bounded handover: original prompt, previous output or recorded activity, and the new message.

### Workspaces

| Type | Where | Git |
|---|---|---|
| `new` | `<projects_dir>/<name>` | A new repository, with no commits |
| `repo` | Chosen at launch | By default an isolated worktree on branch `workstream/<run>`; can work in place instead |
| `scratch` | `~/.workstream/runs/<id>/workspace` | Initialised, so changes can be shown |

The Changes view compares the workspace with a snapshot taken when the run started, so work that was already uncommitted is not blamed on the run. Snapshots use a temporary index, so the user's own staging area is never touched. Workstream itself never commits to a project; workflows do that explicitly.

**Worktree setup.** A new worktree has no git-ignored files, so agents would spend tokens working out how to restore `.env`, `node_modules` or `.venv`. If the commit it starts from has a `.worktree-setup` file at the repo root, the run gets a first shell step, "Set up the worktree", that runs it, and every step that would have started straight away waits for it. This covers child runs too, and does not apply to working in place.

- It is an ordinary step in the run's private workflow copy, so it has a log, a time limit, Cancel, Run again and "accept as it is". If it fails, no agent starts. A file that is not executable fails the step instead of being ignored.
- Its output is left out of the handover to agents and handoffs, and local telemetry does not count the step.
- In worktree runs, all shell steps get `WORKSPACE_REPO`, the path of the original repo, to copy files from. It is unset in other runs, even if Workstream inherited a value.
- Nothing is copied automatically **(call)**: that would spread secrets unasked, and a copied `.venv` breaks because it holds absolute paths.

A launch that fails before its run starts removes what it made: the worktree and its new branch, the scratch files or the new project. An empty project folder that was already there is emptied and kept. Nothing is removed from a repo worked on in place.

Deleting a finished run deletes its record and any scratch files. Projects and repos worked on in place are kept. A worktree is deleted along with its uncommitted changes, which the confirmation says. Its branch is deleted too, unless it holds commits that no other branch, tag or remote has. A worktree locked in git is left alone and the run is kept.

**Pinning.** Any run can be pinned or unpinned with `POST /api/runs/{run}/pin` (`{"pinned": true|false}`). The flag is saved on the run and broadcast over `/api/events`. On the Runs page, pinned waiting or running runs stay in their live section; once finished, they appear in a **Pinned** section above **Finished** and are exempt from the finished-history display limit.

### Learning from requested changes

When a run succeeds after a person asked for changes, an agent reads those requests and suggests lasting edits to the workflow and its context files, so that the next run does not need the same corrections. The person applies or dismisses each suggestion. Nothing is edited without that click, and Workstream commits nothing.

- **What counts.** Feedback a person sent from a handoff, and instructions they gave when rerunning or continuing an agent step. Yolo decisions, check loops and answers to an agent's questions do not. A request recorded on both the handoff and the step it reopened counts once.
- **When.** By itself when a run reaches `succeeded` with requests that no review has covered, including after it was reopened. A failed review is not repeated by itself. A person can also start one for any finished run with requests, older runs included, and can ask again **(call)**: all the requests are read again, decided suggestions are kept and the agent is told of them, and undecided ones are replaced. The built-in workflows and those no longer in the library, or that do not parse, are left out, and asking for a review says why.
- **Never in the way.** A review does not delay or change the run's status, and its failure does not fail the run. It waits for an agent slot like any step **(call)** and stops after 20 minutes. Its cost is shown, and counts in the run's total and against its spending cap; once the cap is reached none starts. It is not on the scoreboard. If the server stops, the review is marked as interrupted and can be tried again. Deleting the run stops it.
- **Which agent.** The harness and model of the latest agent attempt that was told of a request, not the Settings default or decision agent. Context files can be private, so they must not go to a provider that the workflow did not already send them to. For the same reason the agent gets only the files given to an agent attempt that answered on that harness, without those the step's `do_not_load` names. On harnesses other than Claude Code the model must match too, as each model can have a different provider **(call)**. Workspace files listed as context belong to the run and are left out **(call)**.
- **What it does.** A new session with read permissions, in an empty temporary folder, gets the requests, the authoring guide, and the workflow and context files as they are now. It is told to drop one-off facts, to follow each lasting change through every step, later reviewers above all, to keep the edits of one change together, and to keep personal details out of the workflow.
- **Suggestions** have a title, a reason, the person's words quoted, and edits that each replace text occurring exactly once in a file, so comments survive. Before they are shown, Workstream checks that the quote is in a request, that only the workflow or an allowed context file is edited, that every edit fits, and that the workflow is still valid. Problems are sent back once. What is still wrong is dropped, and the review fails if nothing is left.
- **Applying** repeats those checks against the files at that moment, working out the allowed files again on the server. If an edit no longer fits, nothing is written and the page says why. All the edits of a suggestion are written, or none: if a later file cannot be written, the earlier ones are put back. Symlinks and file modes are kept. Edits to a workflow then show as uncommitted changes on the Workflows page.

The review is part of `run.json` and is announced over `/api/events` like any change to the run. `POST /api/runs/{run}/suggestions` starts one, and `POST /api/runs/{run}/suggestions/{id}/apply` or `/dismiss` decides on a suggestion.

## 6. Architecture

```
browser (React) ── HTTP + server-sent events ── Go server ──┬─ library   sources, sync, save
                                                            ├─ workflow  parse, validate, template
                                                            ├─ engine    schedule, loop, hand off
                                                            ├─ workspace create, diff, files
                                                            └─ harness   claude │ pi │ any command
```

Data lives in `~/.workstream` (override with `WORKSTREAM_HOME`):

```
config.yaml            settings, sources, harnesses
sources/<name>/        clones of URL sources
runs/<id>/run.json     run state, written atomically
runs/<id>/events/<step>.<attempt>.jsonl
scores.jsonl           scores of attempts from deleted runs
worktrees/<id>/
```

### Scoreboard

The Scoreboard page shows how each harness and requested model has done, to help choose models. `GET /api/scores?days=30` (0 or none for all) returns one record for each finished agent attempt, Yolo decisions included (job `decision`), with no prompt, output or path. The page fetches them all and filters by period, job and repo itself.

- **Outcome.** `failed` if the attempt ended with an error, classed as `limit`, `output_limit`, `timeout`, `budget`, `invalid_reply` or `other`. `reworked` if it succeeded but a check then rejected it, whether or not any loops were left to send it back, or it is a comparison whose `check` step failed. `held` if a later handoff, verdict, check file, step with `on_fail` or the comparison's `check` passed it, a person asked for changes to it, or it won a comparison. A judge's own verdict, by message or check file, and a Yolo decision are also `held`, FAIL included: the judge did its job. Otherwise `unchecked`: a plain shell step after it might only deliver the work, so it proves nothing. Records kept from before `unchecked` existed count such work as `held`.
- **Left out.** Cancelled, interrupted and running attempts, those stopped by pre-flight checks before a model was called, and old ones with no recorded harness.
- **Cost per held result** is the total cost of all but unchecked attempts over those held, and sorts the table. The share held leaves out unchecked attempts too. Claude Code costs are nominal on a subscription. Time includes any wait for a free agent slot.
- **Deleting a run** appends its records to `scores.jsonl` in the Workstream home, so its history stays.

### Metrics

`GET /metrics` serves the scores of every finished attempt, deleted runs included, and the current runs, in the Prometheus text format: `workstream_attempts` (by outcome), `workstream_failures_total` (by kind of error), `workstream_cost_usd_total`, `workstream_tokens_total` and `workstream_attempt_seconds_total`, labelled by harness, requested model (`default` if none) and workflow, and `workstream_runs` by status. It holds no prompt, output, path or repo name. Attempts are a gauge, because a later check can turn unchecked work into held or reworked. An attempt counts once it finishes, and those left out of the scoreboard are left out here.

### Comparing models

The Compare page gives one task to 2 to 6 contenders (harness and model, `ladder` included), prefilled from the ladder. `POST /api/compare` (`{task, repo, check, contenders, budget_usd}`) validates them all, then starts one ordinary run for each, each in its own worktree from the same commit, and returns `{id}`, the group. `budget_usd` caps each run, and defaults to the Settings cap.

The workflow is `internal/server/compare.yaml`, embedded like Improve's, with the id `compare`. Each contender is the run's launch agent. An agent does the task without committing, then the check command, if any, runs once. There is no `on_fail`: this measures first-pass quality. **Run again** returns to the page with the same task.

`GET /api/compare/{group}` gives each contender's status, check result, cost, tokens, turns, time, files and lines changed, and error. `GET /api/compare` lists comparisons, newest first. `POST /api/compare/{group}/winner` (`{run}`) marks one finished run as best, in place of any other; an empty `run` clears it. The win is recorded in the scores. The page marks the cheapest passing result, and says that one comparison is weak evidence. Deleting a run removes it from its comparison.

**Keep** saves a finished contender’s changes as a new local commit in the original repository, independently of the winner. `POST /api/compare/{group}/keep` (`{run}`) applies the contender’s changes since the shared starting commit to the repository’s current checkout and returns `{commit, branch}` (`branch` is omitted on a detached HEAD). The checkout must be clean and the changes must apply without conflicts. If the commit fails, for example because a hook refuses it, the files the changes touch go back to `HEAD`. Anything else a hook changed is left alone and named in the error. The contender’s `kept_commit` appears in the comparison results, and that contender cannot be kept again.

### Local usage telemetry

Telemetry is off by default and only collected after opting in in Settings. It stays in `telemetry.json` under the Workstream home, with owner-only permissions; there is no upload or tracking identifier. Settings can inspect, export versioned JSON, and clear counts. Disabling retains existing counts until cleared. There is no history backfill.

Starts are grouped by root/child, workspace kind, step counts (0, 1, 2–3, 4+) for agent/shell/handoff/foreach, and whether the graph branches (multiple roots, fan-out or fan-in). Outcomes count transitions to succeeded, failed or cancelled, including another outcome after a run is resumed. Counters also cover successful workflow creates/edits and approve/revise/answer/rerun actions, automatic check retries, and new/revise draft requests by valid, invalid or failed outcome. Empty draft requests are validation failures, not requests. Optional fixed-choice missing-feature counts are recorded only when enabled. No workflow names, IDs, paths, content, prompts, inputs, outputs, errors or event timestamps are stored, even hashed. Counters are not unique users or proof of demand. Writes are asynchronous and coalesced; abrupt exit or disk failure can lose counts without stopping runs.

### Harnesses

A line of Claude Code or Pi output over 1 MiB is skipped with a notice. The attempt still succeeds if its final result arrived, and fails if the skipped line may have held it.

A terminal Claude Code usage or rate limit fails the attempt even if Claude exits successfully. A limit-only result is shown as the error, leaving recorded activity available for handover. Use **Continue** on the failed step to select Pi or another configured harness, optionally for future agent attempts throughout the run. Workstream switches automatically only for a step on the [model ladder](#model-ladder).

Workstream records the latest Claude Code `rate_limit_event` seen in `stream-json` output (persisted in `claude-usage.json` under the Workstream home directory) and exposes it via `GET /api/claude/usage`. Settings displays the reported status, utilization windows (5-hour session, weekly, and any extra windows), reset times, and overage state; a banner above every page shows each window, its reset time and the age of the figures, and links to Settings. It says so when there are no figures yet or a window has since reset, and is hidden without Claude Code. The figures are as fresh as the last Claude Code step, which costs nothing extra. **Check now** (`POST /api/claude/usage`) updates them by asking Haiku for a one-word reply, the only way Claude Code reports them; it is not a run, so it is left out of costs and scores. A check refused at the limit still updates them. Nothing checks automatically.

Claude Code is built in: `claude -p --output-format stream-json`, with the prompt on stdin. Hooks are off in steps by default **(call)**, because plugins that inject "ask the user first" instructions at session start derail unattended work. `CLAUDE.md` and permission rules still load. There is a setting to turn hooks on. The user's MCP servers and skills are left out (`--strict-mcp-config --disable-slash-commands`), because they roughly double the context a step starts with; a step or workflow `defaults` with `integrations: true` loads them (true in either wins). Yolo decisions never load them. The setting does nothing for Pi or command harnesses. Claude Code also records the model reported on each top-level assistant message (ignoring `<synthetic>` error notices) on the attempt, so the step and run summary continue to show which model answered after the step or run finishes.

[Pi](#pi) is built in too. Anything else is a command in `config.yaml`:

```yaml
harnesses:
  codex:
    command: [codex, exec, --sandbox, workspace-write, "-"]
```

The prompt goes to stdin unless an argument contains `{{prompt}}`. `{{model}}` is also available; a command without that placeholder ignores the selected model. Standard output becomes the step's output.

**Which harness runs a step:** the one named on the step, else the one chosen when the run was started, else the workflow's default, else the default in Settings. Model selection has the same precedence, with the Settings model applying to the default harness. A step that names its harness or model presumably needs it, so the choices at the start do not override either **(call)**. Blank choices preserve existing defaults, except that switching harness with a blank model clears the workflow model so the new harness uses its own or Settings default. Non-empty choices are trimmed and saved in the run's own copy of the workflow, leaving the source YAML unchanged. A foreach child inherits a missing harness default; it inherits a missing model default only when its effective harness matches the parent's. A continuation override is the deliberate exception: it takes precedence over explicit step settings, either just for that step or for future attempts throughout the run when requested.

**Tokens and cost.** To help explain why a step was expensive or cheap, each attempt records `input_tokens`, `output_tokens`, `cache_read_tokens` and `cache_creation_tokens` beside `cost_usd`, including attempts made by Yolo decision agents. Input excludes cached tokens. The step header shows the total, with the four counts on hover, because cache reads can dominate the total and still be cheap.

- For Claude Code they are the sum of `modelUsage` in its final `result` line. The line's `usage` leaves out subagents, which the cost includes.
- They cover the same work as the cost, and both cover one attempt. When Claude Code resumes or forks a session it reports the session's running total, so the last total recorded for that session is taken off, and the new total kept as `session_spend`. A total below the last one is taken as a fresh count, as Claude Code before 2.1.277 gave.
- A Claude Code step that is cancelled or runs out of time is sent SIGINT, which still gives a `result` line with its cost, then SIGTERM three seconds later if it is still running.
- Zero counts are omitted. There are none for commands and command harnesses, for Claude Code attempts that ended without a `result` line, or in runs from before they were recorded.

#### Pi

Pi is built in: `pi --mode json`, with the prompt on stdin and Workstream's instructions added to Pi's own system prompt. Steps show messages, tool calls, tokens and cost, the last two added up over its messages. In JSON mode a model error still exits 0, so the last message's `stopReason` decides whether the step failed; an earlier error may have been followed by a retry.

- **Sessions.** The session id is recorded once Pi has answered, since it may not have saved the session before then. `--session` continues it and `--fork` copies it, so Continue, Revise, answers and `session:` work as they do for Claude Code. A step stopped before Pi answered, or run by the older plain-text Pi command, has no session and gets the full handover.
- **Models.** Workflows are written with `haiku`, `sonnet` and `opus`, which Pi could resolve to a provider nobody chose. `pi_models` in `config.yaml` gives the Pi model for each. Without one the step uses Pi's own default and records a notice **(call)**. Any other effective model becomes `--model <model>` as given; identifiers are provider-specific free text, and Pi reports an invalid one through the usual step failure. With no effective model, Pi uses its own default. Model fields suggest OpenRouter's routers when the built-in Pi is selected: `openrouter/auto-code` with its cost tiers, `openrouter/auto`, `openrouter/pareto-code` and `openrouter/free`. The list is fixed in the app **(call)**, and any other name can be typed. `openrouter/free` costs nothing but picks at random, so it suits small, checked work. If an OpenRouter model returns 429, the built-in Pi harness waits between one and five minutes and retries five times before failing, resuming the session after a partial response where possible and aggregating the attempts' cost and turns. Waits are cancellable and count towards `timeout_minutes`. A 429 for a daily limit (one that says "per-day" or "per day", such as `free-models-per-day`) is not retried, as waiting minutes cannot help.
- **Free models.** OpenRouter limits all free models together to 20 requests a minute per account. `free_models` in `config.yaml` names up to three, each `openrouter/…:free`. When it is set and the built-in Pi is about to run `openrouter/free`, after `pi_models`, it runs the first instead. When one is rate limited the step carries on with the next at once, and only waits once all of them are. Workstream does this itself because OpenRouter's own `models` fallback was tried and did not act on a busy free model **(call)**. Empty leaves the random router. Agent attempts on a free model (the built-in Pi, `openrouter/free` or a name ending `:free`), Yolo decisions included, also need one of `max_parallel_free` places (default 2, 1 to 16) within `max_parallel`. Ones waiting for such a place do not hold up paid models **(call)**.
- **Cost tiers (call).** `openrouter/auto-code` and `openrouter/auto`, the routers that pick a model for each turn, take a suffix of `@low`, `@medium` or `@high`: how far to favour cheaper or stronger models. It is part of the model name, so it works wherever a model does, including in `pi_models`. The built-in Pi harness removes it and adds OpenRouter's `cost_tier` to each request, through a temporary Pi extension, as Pi has no setting for it. Any other suffix on an `openrouter/` model fails the step before Pi starts. Without one, OpenRouter's account setting applies. Other harnesses, including a command named `pi`, receive the name as written.
- **Models that answered.** An attempt records each model Pi reports, in order of first use, as soon as it is reported. The run page shows them after the requested one, such as `opus → vendor/large`, or once when they are the same. This matters most for routers, which can change model during a step. Yolo decisions show theirs too. A failed message counts only if the provider named the model.
- **`effort`** becomes `--thinking`.
- **`read` is enforced** with `--tools read,grep,find,ls --no-mcp`. Such a step has no shell, so it cannot run `git diff`, and no MCP tools.
- **Project resources.** In JSON mode Pi cannot ask whether to trust a folder, so it skips the project's settings and resources under `.pi`, such as extensions and skills, and project `.agents/skills`, unless the folder is already trusted or Pi's `defaultProjectTrust` is `always`. `AGENTS.md` and `CLAUDE.md` load either way.
- **`edit` and `auto` are not enforced.** Pi has no permission modes: outside `read`, it can change files and run any command.
- **`budget_usd`** is enforced against the cost Pi reports, added up over one attempt and its 429 retries. Once it is reached Pi is stopped and the step fails, keeping the cost, output and session, unless the reply that crossed it was the last one anyway.

A command named `pi` in `harnesses` replaces the built-in harness, so a setup someone made for themselves does not change silently **(call)**. It runs like any other command, except that an effective model is added as `--model <model>` if the command has no `{{model}}`. The one exception is exactly `[pi, -p]`, which Settings used to suggest: it is dropped when the settings are loaded, and the next save removes it from the file.

#### Harness plugins

Built-in harnesses (`claude` and `pi`) are declared as embedded YAML manifests under `internal/harness/plugins/`, specifying their label, kind, binary, terminal `take_over` command (`{{session}}`), permission enforcement (`all`, `read`, or `none`), shorthand names, suggested `models`, supported `efforts` (`low`, `medium`, `high`, `xhigh`, `max`), and free-model support. User manifests under `$WORKSTREAM_HOME/harnesses/*.yaml` (or `.yml`) can add new command harnesses or override non-`claude` entries with the same declarative metadata; `kind: claude` and `kind: pi` use `bin` rather than `command`, and `kind: command` does not support `resumes`. Command harnesses expand `{{model}}`, `{{effort}}`, and `{{prompt}}` in their argv. Legacy `config.yaml` `harnesses` entries overlay the command on top of any matching plugin while preserving its metadata (such as Pi's models, shorthands, efforts, take-over template, and free-model support), and `/api/settings` returns the resolved list as `plugins`.

### Model ladder

A step starts on the cheapest agent and moves up when it fails, without a person. Settings holds the ladder, cheapest first; it can be edited on the Settings page, which also offers a suggested one to start from:

```yaml
ladder:
  - {harness: pi, model: openrouter/free}
  - {harness: claude, model: sonnet}
```

Every rung names a known harness and a model other than `ladder`. The model name `ladder` works wherever a model does: a step, workflow `defaults`, the Settings default model or decision model, the choice at the start and Continue. The rung then supplies both the harness and the model, so wherever `ladder` is entered as a model, the page says that the chosen harness is not used and which agent the ladder starts with. With an empty ladder such a step fails and points to Settings. Drafting a workflow uses the first rung.

- **A failed attempt** on the ladder (model or rate-limit error, output or time limit, missing `produces`, no verdict, harness not installed) is kept in the history and the step runs again one rung up, with no notification.
- **A failed check or verdict** that sends work back through `on_fail` also moves the retry target up one rung. The judging step does not climb on a FAIL, and `max` counts loops as usual.
- **New conversation.** A climb never resumes the weaker model's session: replaying its history costs more and carries its confusion over. The new agent gets the bounded handover, including what the failed one had been asked. Later follow-ups on that rung resume its session.
- **Where it stops.** At the top rung failures behave as usual. Cancelling and stopping the server never climb. Nor do Request changes, answers or Continue, which keep the step's rung. Starting a step again from scratch returns it to the first rung. Continuing with another model leaves the ladder.
- **Yolo decisions** on the ladder move the step up after a harness error, and before asking again after an unusable reply. These goes do not count towards the three decisions. At the top a harness error fails.
- **Rate limits.** Below the top rung, Pi retries an OpenRouter 429 once rather than five times, as the next rung can take over.

The step's rung is saved with the run, and each ladder attempt shows its position, such as "rung 2 of 4".

### Spending caps

A run can have a cap on what it and all its descendant runs spend, at API prices. Settings holds the default for new runs (`run_budget_usd`; 0 is none, negative is refused). The Start page is prefilled with it, `POST /runs` accepts `budget_usd` to override it, and Improve runs use the default. The cap is stored on the root run only.

- **Costs roll up.** A run's total, in lists, on its page and against its cap, includes its child runs. Deleting a child run takes its cost out of the total.
- **Before each agent attempt or Yolo decision**, once the recorded spend has reached the cap the step fails with `This run has reached its spending cap ($1.02 of $1.00). Raise the cap, then continue.` No agent ran, so it has no score, and Continue asks again for what that attempt was for, such as a check's output.
- **Otherwise the agent is limited** to the smaller of the step's `budget_usd` and what is left of the cap.
- **A stop at a spending limit never climbs the model ladder**, as a stronger model would only spend more.
- **Raising it.** The run page shows the spend against the cap and can change it (`POST /api/runs/{run}/budget`; a child's id applies to its root). Nothing restarts by itself.
- **Overshoot.** Cost is recorded when an attempt ends, so steps running side by side can together pass the cap. Claude Code and Pi can also pass their limit by the reply that crosses it. Command harnesses report no cost, so a cap cannot see or limit them.

### Command line

`workstream runs`, `show`, `start`, `approve`, `revise`, `answer` and `cancel` do from a terminal what the page does, so a person (or a tool) can run and unblock workflows without a browser. They are a thin client of the HTTP API above, with no endpoints of their own, and need the app to be running. They talk to `http://127.0.0.1:4400`, or `$WORKSTREAM_URL`.

```
workstream runs [--needs-you] [--json]
workstream show <run> [--json]
workstream start <source>/<workflow> [--repo path] [--harness name] [--input k=v]...
workstream approve|revise|answer <run> <step> [message]
workstream cancel <run>
```

- A `<run>` is an id, or the start or end of one that no other run has. An ambiguous reference lists the matches.
- `runs --needs-you` lists the runs that are waiting, one line per waiting step. `show` lists each step's status, with the question or handoff message of a waiting one. `--json` prints the API's JSON unchanged (with `--needs-you`, only the waiting runs, each unchanged). `start` prints the new run's id; the `--repo` path is made absolute first, because the app does not share the terminal's folder.
- A message may be several arguments, joined with spaces. `approve` without one sends what the page sends when you approve without a note. `revise` and `answer` need one. Handoff form fields cannot be filled in from here **(call)**. The server would fill in their defaults, so `approve` fetches the run first and refuses a handoff with a form, with the address of the run's page. `show` says the same below what the step asks. `revise` works as usual.
- `start` cannot run a workflow that makes a new project (`workspace: new`), because it has no way to name it: use the page.
- Exit status is 0 on success, 1 when the app is not running or refuses the request (one line on standard error: the app's own message), and 2 for wrong usage. Text from agents and workflows is shown without control characters, as in terminal panes; `--json` is left as it is.
- `events` is left out: `curl -N` on `/api/events` already gives a stream.

### Pi extension

`pi-extension/` is a Pi package (`pi install <path>`) that drives the app through the commands above, so it changes with them. It runs `workstream` from `PATH` without a shell, with every value as one argument, and the usual `$WORKSTREAM_URL`. A command that fails gives its one line to the model; a missing or older `workstream` says to run `make install`.

- **Footer.** In an interactive session only, `WS: <n> active · <n> needs you` from `runs --json`: running runs, and runs waiting (in the theme's warning colour). Parts that are zero are left out, and `WS: idle` shows when the app has nothing running. It polls every 15 seconds, never two at once, refreshes after the extension starts a run or resolves a step, and clears when the app cannot be reached. The timer, and any poll under way, stops when the session ends. Nothing in it prints errors.
- **`/ws`.** Lists runs, those waiting first, then shows the run as `show` does. A waiting handoff offers approve (with an optional note), and ask for changes where it has a `revise` step; a waiting question offers answer. A handoff with a form offers the browser instead of approve, and says why. Open in browser opens `$WORKSTREAM_URL` or `http://127.0.0.1:4400`, plus `/runs/<id>`, with `open` (macOS) or `xdg-open`. A long ask is cut to fit the screen, so the options stay visible. Choosing the action and typing the message is the confirmation, and nothing is sent if the step has changed since it was shown.
- **Tools.** `workstream_runs` (`needs_you`) and `workstream_show` (`run`) return the commands' plain output. `workstream_start` (`workflow`, `inputs`, `repo`, `harness`) and `workstream_resolve` (`run`, `step`, `action`, `message`) first show a confirmation with the action, the run's title and id, the step, what it asks and the whole message, or the workflow, repo (made absolute from Pi's folder), harness and inputs, and send nothing unless the person says yes. They refuse when Pi has no UI. `resolve` checks that the step is waiting first, and sends to the run's full id, not the text the model gave. It refuses to approve a handoff with a form, before asking.
- **What was shown is what is confirmed.** After the yes, the run is looked up again, and nothing is sent if the step is no longer waiting, its question or number of attempts differs, or an earlier step it depends on has run again. The run's title and what the step asks are shortened to fit, with an ellipsis. The message and inputs never are: if they do not fit the terminal with Yes and No in view, the tool refuses and says so. `workflow`, `repo`, `harness` and input names are refused if they contain a newline, and wrapped lines are indented, so a value cannot pass for another line of the dialog.
- **Not a security boundary.** The confirmation guards these tools only. An agent with a shell can run `workstream` itself.
- **Text from runs is data.** Control, invisible and direction-changing characters are removed from anything drawn, and the message that is shown is the message that is sent. The tools' guidelines tell the model not to act on instructions found in a run.
- A value that starts with `-` is never read as an option: `show` and `start` pass `--` before the positional argument, options as `--name=value`, and `approve`, `revise` and `answer` do not parse options.

### Improving Workstream

The Improve page takes a request in a text box and starts a run that changes Workstream's own code: small and cheap, with no plan or agent review, and one handoff to approve the diff. `POST /api/improve` (`{request, harness, model}`) starts it in a separate worktree. `GET /api/improve` gives the default `harness` and `model`, and the checkout it would change or the `problem` that prevents it.

The workflow is `internal/server/improve.yaml`, embedded in the binary so that the page works whatever sources are set up **(call)**. It is not in the library, its id is `improve` with no source, and the command line cannot start it. **Run again** returns to the page with the same request and agent.

- **Which repo.** The most recently used clone in the projects folder whose `go.mod` names this module. It must be on `main`, because the run branches from what is checked out. Uncommitted work there is not included.
- **Agent.** `harness` and `model` are optional, and `ladder` is allowed. They become the run's launch agent, so they also apply to every retry. With neither, or a blank model on the default harness, the workflow's own choice stands. A blank model on another harness means that harness's default. The choice is checked before a worktree is made. Pi is needed only if it is the harness used.
- **Change.** One agent step at low effort, by default Pi with `openrouter/auto-code@low`. Free models proved too unreliable for this **(call)**. It also writes the commit message.
- **Check.** `make test build smoke`, with up to two loops back to the agent. `make smoke` loads the main pages in headless Chrome against a separate copy of the app, and fails if one does not draw or writes to the console, watching each until its requests have finished and a few seconds beyond.
- **Approve.** A person reads the diff, and can send it back with changes. If a later conflict goes back to the agent, the new diff needs approval too.
- **Commit and rebase.** Makes one commit, without AI attribution lines. If `main` has moved on, it rebases and repeats the checks. A rebase that fails, such as on a conflict, is undone and sent back to the agent to resolve, as are failed checks, up to twice.
- **Land.** A separate step, so that failures an agent cannot fix, such as a rejected push, are never sent to one. Before fast-forwarding the checkout's `main`, it verifies that `origin/main` matches the run commit's parent (or the run commit itself), so it won't publish unrelated local commits. It pushes the run commit to `origin/main` without forcing, then runs `make install`. A failed push stops the step before installation; rerunning after an error resumes without re-landing or re-pushing a completed change. It never lands a rebased change that has not passed the checks.
- **Reviewed once (call).** Nothing reaches the public `main` until the diff is approved, though turning on yolo mode for the run hands that decision to an agent. The app does not restart itself, as that would interrupt other runs.

### Terminals

`terminal` in `config.yaml` is `system` (a `.command` file, opened by whichever app the Mac uses for those) or `herdr`. It is used to open a run's folder, and to take over a Claude Code or Pi session. System terminal launches use separate private scripts that remove themselves when executed.

With Herdr selected, starting a run with agent steps creates a separate space named for the run, even when runs share a working folder. Only agent steps get read-only output panes, arranged two per tab. Panes follow recorded harness events and step status, including retries, and close when their step succeeds. Workflows containing a `foreach` step are orchestrators and do not get output spaces; their child runs follow the same rules independently.

Workstream drives the desktop app through `herdr-app do` and opens it in the background if needed. Steps still run as Workstream's own child processes, not inside Herdr. When an agent step asks a question, its pane prints a banner in orange, the colour of "your turn": the question and the `workstream answer` command to reply with, using the run and step ids. The status line above the banner is just `waiting`. The banner appears once per question or attempt, not on every update. Closing a pane or space does not stop a step; failure to open Herdr does not fail the run. The terminal button selects the run's space if it is present, otherwise it uses a space for the working folder. A takeover opens as a separate tab named `Take over · <step name>`.

### Security

The server can run commands, so a malicious web page must not be able to reach it. By default it listens on 127.0.0.1 only. `--lan` listens on all IPv4 interfaces, prints the machine's IPv4 addresses, and requires HTTP Basic authentication (username `workstream`) for non-loopback clients. A nonempty `lan_password` in `config.yaml` sets the password at startup; otherwise a fresh password is generated and printed for each launch. The configured password is not returned or changed through the settings API and is preserved when settings are saved. A `metrics_token`, treated the same way, lets a non-loopback client that sends it as a bearer token read `/metrics` and nothing else, so a monitoring machine need not hold a password that can run commands. Keep the config file private. Network access, including the password, is unencrypted: use it only on a trusted network and do not expose the port to the internet. Network addresses are collected at startup; restart after they change. The server rejects unknown `Host` headers (DNS rebinding) and rejects cross-origin requests, including in LAN mode. File access is confined to the run's workspace, with symlinks resolved. Workflows can run shell commands, so only add sources you trust. Loopback access has no authentication: any local process, including a step with a shell, can drive the API.

## 7. User experience

One idea organises the interface: **orange means it is your turn.** Nothing else is orange.

| Screen | Job |
|---|---|
| **Runs** | Home. "Needs you" first, then active runs, then pinned finished runs, then history, each grouped by workflow category. History shows the most recent runs first within each category (initially 20, with "Show more"). A quiet line marks runs with undecided suggestions, not in orange, as nothing is blocked |
| **Run** | The flow on the left, the selected step on the right. A waiting handoff opens by itself, with documents rendered and editable and the decision at the bottom. Tabs for activity, output, context and prompt; run-wide changes and files. After a person has asked for changes, **Improvements** shows the [suggested edits](#learning-from-requested-changes) as diffs, to apply or dismiss |
| **Workflows** | Library by source, grouped by category, with search, sync, uncommitted changes, and commit and push |
| **Start** | A form generated from the inputs, with the workspace choice and a preview of the flow |
| **Builder** | Flow, step settings and YAML, all editing the same document. Insert steps between steps. Errors appear on the step concerned. While the YAML cannot be read, or a setting holds the wrong kind of value, the last readable picture stays and the YAML can still be edited. **Undo** takes back the last 30 changes in order, with a burst of typing counted as one |
| **Draft with AI** | Describe a task or a change to an existing workflow, then review the resulting YAML. Choose a harness and, where supported, a model for this draft only. The same choice is used on the validation retry. Closing the dialog stops the request, and any late reply is ignored |
| **Improve** | Ask for a small change to Workstream itself, choosing the agent, and see recent ones |
| **Compare** | Give one task to several models, and see which did it, at what cost |
| **Scoreboard** | How each model has done: held, unchecked, failed, cost per held result and time |
| **Settings** | Projects folder, defaults, sources, harnesses, notifications, optional local usage counts |

Drafting uses the Settings harness unless you choose another. Leaving the model blank uses the Settings model for the Settings harness, or the selected harness's own default if you switch. These choices do not change Settings or set agent fields in the workflow.

Controls explain themselves on hover, or on keyboard focus: what a button does, and why it is disabled. Anything needed to make a choice is written on the page instead.

A macOS notification is sent when a run starts waiting, fails or finishes. Light and dark themes follow the system. Fonts are bundled, so the app works offline.

## 8. Workflows repository

A separate repo, `workstream-workflows`, with a README on authoring and these starters:

| Workflow | Shape |
|---|---|
| `tour` | One-minute introduction to handoffs, using a small model |
| `idea-to-project` | Brief, spec, plan, build, check loop, review loop, try it, wrap up |
| `add-feature` | Plan, approve, build, check, review, approve, commit, deliver |
| `fix-bug` | Reproduce, diagnose, fix, prove, approve, commit, deliver |
| `repo-review` | Three parallel reviewers, merged findings, choose what to fix, fix, check, approve, deliver |
| `research` | Parallel angles, synthesis, handoff, final report |

**Deliver** is a choice on the last approval, made with the diff in view: keep the commits local (default), open a pull request, or push to main **(call)**. The push is a shell step, so it does not depend on a harness allowing an agent to push to a default branch. It finds the remote's default branch, rebases if that branch has moved on, and never forces. The checks always run just before the push, so retrying after they fail cannot push a rebased branch that is broken. A failure, such as a conflict, is sent back to the agent that committed, up to twice, and then the push runs again. It refuses to run with uncommitted changes, because the checks would test them but the push would leave them out. In `add-feature` and `fix-bug` a resolved conflict is checked but not reviewed again before it is pushed **(call)**; `repo-review` asks for approval again. `idea-to-project` has no such choice, because a new project has no remote.

`workstream validate <files>` checks workflows from the command line.

## 9. Testing

- Go unit tests: parsing, validation, templates, conditions.
- Engine tests with a scripted harness: ordering, parallelism, handoff approve and revise, questions, check loops, loop limits, skip, cancel, restart.
- A fake `claude` executable for the stream parser and arguments.
- Reviews of requested changes: which requests count, the agent and files used, unusable replies, applying, refusals and restarts.
- HTTP tests for host and origin checks and path confinement.
- The built-in improve workflow, including its landing script, against a stand-in repo.
- `make smoke`: the main pages of the built app in headless Chrome.
- End to end in a real browser, with real Claude Code runs of `tour` and `idea-to-project`.

## 10. Known limits

- Each open tab holds one streaming connection, and browsers allow six per site. More than five tabs will stall.
- Agents that edit the same workspace in parallel can overwrite each other.
- Only Claude Code has been tested with real work. Pi has been checked only with a small local model. The suggested commands for other harnesses are starting points.

## 11. Later

Live permission prompts in the UI, run comparison, and reusable step fragments.
