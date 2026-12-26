# Writing workflows

Runs may opt into Yolo mode: an agent reviews handoffs, supplies form fields, requests revisions and answers questions instead of a person. Design handoffs with clear review criteria and field descriptions; unavailable human-only information causes the run to fail rather than wait. Yolo does not change the workflow's permissions or guarantee success. Scheduled runs always use Yolo mode, so a workflow meant to run on a schedule must not depend on a person being available.

A workflow is one YAML file in the `workflows/` folder of a source. Its file name is its id.

```yaml
name: Write a changelog
description: Summarise recent commits, check the draft with me, then save it.
category: work
tags: [writing]

inputs:
  - id: since
    label: Since which tag or commit?
    type: string          # string | text | select | boolean | number
    default: HEAD~20
    required: true
    help: Anything git understands

workspace: repo           # new | repo | scratch

defaults:                 # used by every agent step unless it says otherwise
  model: sonnet

steps:
  - id: draft
    name: Draft the changelog
    type: agent
    prompt: |
      Summarise the commits since {{inputs.since}} for users, not developers.
      Write the result to CHANGELOG-draft.md.
    produces: [CHANGELOG-draft.md]

  - id: approve
    name: Approve the wording
    type: handoff
    message: Edit the draft directly, or send it back with comments.
    revise: draft

  - id: save
    type: shell
    run: mv CHANGELOG-draft.md CHANGELOG.md
```

## Category

An optional top-level `category` groups the workflow in the library and its runs on the Runs page. Choose exactly one of:

- `wellness`
- `gaming`
- `programming`
- `work`
- `life advice`
- `brainstorming`
- `problem solving`

Each has a fixed colour and a heading, shown in the order above. The category is also searchable on the Workflows page. Workflows without one come last, under Uncategorised, or have no heading if nothing beside them has a category. Runs inherit it from the workflow snapshot saved when they start, so changing the source workflow later does not change existing runs.

## Context

An optional top-level `context` lists text files whose contents every agent step is given, such as facts about you or rules you want followed. Keep each fact in one file and point workflows at it, instead of copying it into prompts.

```yaml
context:
  - ~/notes/about-me.md
  - /Users/sam/notes/house-style.md
```

Each entry is a full path or starts with `~/`. The files are read when a run starts, so edits reach the next run, and the run keeps what it read. A run does not start if a file is missing, is not text, or the files come to more than 256 KiB. If a file's front matter has a `review_by: YYYY-MM-DD` that has passed, each agent step says so in its activity.

Only agent steps get the files. Shell steps, Yolo decisions and child workflows do not: a child uses its own `context`. The files go to whichever model runs the step, so for private ones set `harness` on each step. A `harness` under `defaults` gives way to the choice made when a run starts.

An optional top-level `scaffold` names a template directory (relative to the workflow's source directory, a full path, or starting with `~/`) copied into the workspace before the base snapshot so changes show only later work. `.git/` directories are skipped, symlinks are rejected, and existing files in `repo` workspaces are never overwritten.

Individual agent steps can override this with their own `context` list. Omitting it inherits the top-level `context`; setting `context: []` sends none. A step's list may mix factory paths (full path or `~/`, snapshotted at launch) with workspace-relative paths (read right before the step runs, rejecting empty strings, `..` escaping the workspace and `.git/`). Step-scoped entries are tagged with `kind="reference"` or `kind="working"`, and `review_by` notices apply only to that step's factory files.

## Workspace

| Value | The run works in |
|---|---|
| `new` | A new project folder with its own git repo. A cron schedule adds the date to a name that is already used |
| `repo` | An existing repo, by default in a separate worktree and branch |
| `scratch` | A private folder, for research and writing |

If the repo has a committed, executable `.worktree-setup` script at its root, a run in a new worktree runs it before the first step, to install dependencies or copy `.env`. Workflows do not need to do this themselves. If it fails, the run stops before any agent starts.

## Settings for every step

| Setting | Meaning |
|---|---|
| `id` | Required. Lowercase letters, numbers, `-` and `_` |
| `type` | Required. `agent`, `shell`, `handoff` or `foreach` |
| `name` | Shown in the app |
| `needs` | List of steps that must finish first. Left out: the step above. `[]`: start straight away. Steps that are ready together run in parallel |
| `when` | Skip the step unless true: `inputs.pr`, `inputs.kind == api`, `steps.choose.fields.fix != no` |

## Agent steps

| Setting | Meaning |
|---|---|
| `prompt` | Required unless `contract` is set. What to do |
| `contract` | Workspace-relative markdown contract file read at attempt start in place of `prompt` (mutually exclusive with `prompt`). Its `Do NOT load:` line merges into `do_not_load`; backticked `## Inputs` paths are checked at pre-flight but not auto-inlined |
| `check_file` | Workspace-relative verdict file (mutually exclusive with `verdict: true`). First non-empty line must be `pass`, `fail`, or `fail: <reason>`. Each attempt must write it: one left from before does not count |
| `produces` | Files that must exist afterwards. The next handoff shows them |
| `session` | Continue a copy of an earlier agent step's conversation when the selected harness owns its latest session; otherwise receive its output as context |
| `verdict: true` | The agent judges the work and ends with PASS or FAIL |
| `on_fail` | With a verdict: `{ retry: <earlier agent step>, max: 3 }` |
| `model` | `ladder`, `haiku`, `sonnet`, `opus`, or a full model name. `ladder` starts on the cheapest agent in the Settings model ladder, which replaces `harness`, and moves up when the step fails; once a ladder is set up it is the recommended default for coding steps. On Pi, the first three use the Pi models set in Settings, or else Pi's default. With `harness: pi` only, OpenRouter can pick the model: `openrouter/auto-code` for coding, `openrouter/auto` for other work, either with `@low`, `@medium` or `@high` to favour cheaper or stronger models, or `openrouter/free` for small zero-cost tasks. Command harnesses receive the model only where their command contains `{{model}}` |
| `effort` | `low`, `medium`, `high`, `xhigh` or `max` |
| `permissions` | `read`: look only. `edit`: change files. `auto` (default): routine work goes ahead, risky actions are blocked. `full`: no checks. Pi enforces only `read`, where the agent has no shell (so no `git diff`) and no MCP tools; other harnesses enforce nothing |
| `harness` | `claude`, `pi`, or one defined in Settings |
| `timeout_minutes` | Default 60 |
| `budget_usd` | Stop when the step has cost this much. Claude Code and Pi only: command harnesses report no cost, so neither this nor a run's spending cap can see them |
| `integrations` | `true` loads the user's own MCP servers and skills, which roughly doubles the starting context. Off by default; `true` on the step or in `defaults` wins. Claude Code only: it does nothing for Pi or command harnesses |
| `context` | Overrides top-level `context` for this step (`[]` sends none). May mix factory paths (full or `~/`) and workspace-relative files |
| `do_not_load` | List of paths the prompt explicitly tells the agent not to load or read |
| `handover` | `auto` (default) or `none` (also allowed in `defaults`). `none` suppresses automatic `<handover>` blocks while keeping explicit `{{steps.<id>.output}}` templates |
| `context_budget` | Most estimated tokens (four bytes each) a step may start with, such as `8000` (also allowed in `defaults`). Counts Workstream's instructions, context files, handover, and the prompt or contract, not files the agent opens itself |
| `budget_action` | Over the budget, `warn` (default) adds a notice and `fail` stops the step before the agent runs (also allowed in `defaults`) |

Each agent automatically receives the final message of the steps it directly follows, so prompts do not need to repeat it. Agents already know they are unattended, and that they may stop and ask a question if they are truly blocked.

The harness and model chosen in **Draft with AI** or **Change with AI** apply only to the agent writing the YAML, not to the steps that will run it. Those choices do not set the YAML `harness` or `model` fields.

At launch, a person can choose a harness and model for steps that do not name their own. Blank fields preserve workflow and Settings defaults, except that switching harness with a blank model clears the workflow model. The choices affect only the run's private workflow copy; the source YAML is unchanged. A foreach child inherits a missing harness default, and inherits a missing model default only if its effective harness matches the parent's. Pi receives any effective model, including explicit step models, with `haiku`, `sonnet` and `opus` replaced as described above.

When a person continues a failed or cancelled agent (including one stopped by a Claude Code usage limit), they can override its harness and model for later attempts, or for future agent attempts throughout the run. That explicit choice takes precedence over these workflow settings. A different harness receives bounded history rather than the old conversation, and its own permission rules apply; do not assume it enforces `permissions: read`.

## Shell steps

| Setting | Meaning |
|---|---|
| `run` | Required. Runs with `bash -c`. A non-zero exit is a failure |
| `check_file` | Optional workspace-relative verdict file checked after exit 0. First non-empty line must be `pass`, `fail`, or `fail: <reason>`. Each attempt must write it: one left from before does not count |
| `on_fail` | Send the output back to an agent to fix: `{ retry: build, max: 3 }`. That step and everything after it runs again |

`{{...}}` is not allowed in `run`. Use quoted environment variables: `"$INPUT_SINCE"`, `"$STEP_DRAFT_OUTPUT"`, `"$STEP_APPROVE_FIELD_NAME"`. `"$WORKSPACE"` is the folder the run works in. In a separate worktree, `"$WORKSPACE_REPO"` is the original repo; it is not set when working in place, or for `new` and `scratch`. Ids are upper-cased and `-` becomes `_`. A workflow is invalid if distinct declarations produce the same full environment variable name.

## Handoffs

| Setting | Meaning |
|---|---|
| `message` | What the person should look at or decide |
| `show` | Files to display. Left out: files produced by the steps it follows. `[]`: lead with the changes instead |
| `fields` | A form, in the same format as `inputs` |
| `revise` | The earlier agent step that receives "request changes". Without it the person can only approve |

## For-each steps

Loop over a list and trigger another workflow for each item.

| Setting | Meaning |
|---|---|
| `items` | Required. A template that evaluates to a JSON array or newline-separated list (leading `- `, `* `, `+ ` or `1. ` markers are stripped) |
| `workflow` | Required. The workflow to trigger, as `source/name`, or just `name` to check the current source first |
| `title` | Optional title template for each triggered run. May use `{{item}}` and `{{index}}` (1-based) |
| `with` | Map of child input ids to template values. May use `{{item}}` and `{{index}}` |
| `parallel` | `true` to start all triggered runs at once instead of one after another (default `false`) |

```yaml
  - id: fix_each
    name: Fix each issue
    type: foreach
    items: "{{steps.triage.output}}"
    workflow: add-feature
    title: "Fix: {{item}}"
    with:
      feature: "{{item}}"
```

The step waits for every triggered run to finish (including any handoffs they pause on) and collects a summary as its output. If a triggered workflow uses a `repo` workspace, it gets its own worktree of the parent run's repo. If any triggered run fails, this step fails. Cancelling the parent run cancels active triggered runs. Nesting is limited to 5 levels.

Starting a workflow containing `foreach` offers an optional launch harness/model override for that run and all descendant runs, replacing even explicitly pinned agent settings. A blank model uses the selected harness's default; without an override the workflow settings remain unchanged. Continue choices on a run take precedence over the launch override but do not propagate to its children. Command harnesses may not enforce child permission settings and receive models or effort only via `{{model}}` and `{{effort}}`.

When Herdr is selected, a workflow containing `foreach` is treated as an orchestrator: only its non-orchestrating descendants with agent steps get output spaces. Each agent step gets a live pane that closes when it succeeds.

## References

`{{inputs.x}}`, `{{steps.x.output}}`, `{{steps.x.fields.y}}` and `{{workspace}}` work in `prompt`, `message`, `items`, `title` and `with`. `{{item}}` and `{{index}}` work in `title` and `with` inside a `foreach` step. A step can only refer to steps that run before it.

## What works well

- Put a handoff where a wrong turn would be expensive: after a plan, and before anything leaves the machine. Let checks and reviewers handle the rest.
- Have agents write plans and specs to files. Files survive between steps and can be edited at a handoff.
- Follow building with a shell step that runs the tests, with `on_fail` pointing back to the build step.
- Before invoking an agent step, Workstream automatically checks every declared workspace-relative working input from `context` and from `## Inputs` in `contract` (requiring non-empty files, or existing readable directories when a path ends with `/`, and rejecting paths or symlinks outside the workspace or inside `.git/`). If any check fails, the step fails straight away without launching the harness and logs every problem with its source (`context` or `contract:<path>`).
- For deterministic stage verification beyond input existence and size (such as checking links, quotes or frontmatter), add a `shell` step with `on_fail` before advancing:

  ```yaml
  - id: verify_draft
    name: Verify draft
    type: shell
    run: python3 _tools/links.py stages/02_script/output/script.md && python3 _tools/quotes.py stages/02_script/output/script.md && python3 _tools/frontmatter.py stages/02_script/output/script.md
    on_fail: { retry: script, max: 2 }
  ```
- Give reviewers `permissions: read` and a fresh session, so they judge the work and not the reasoning behind it.
- Tell a reviewer what is worth failing for. Each round starts with a fresh pair of eyes, and without a clear bar it will always find something new.
- Several agents editing the same files in parallel will clash. Parallel steps suit reading and researching.
