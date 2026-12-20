# Workstream

Build and run workflows of Claude Code sessions, shell commands and **handoffs**: the points where work stops and waits for you.

- **Repeat a task.** Describe it once in YAML, then run it with different inputs.
- **Grow an idea.** Start with a sentence and finish with a working, tested project, deciding only what needs deciding.

Everything runs on your machine, using your existing Claude Code login, `CLAUDE.md`, skills and permission rules.

## Start

You need Go 1.27+, Node 22.12+ (an nvm copy is found automatically), git and [Claude Code](https://claude.com/claude-code).

```sh
make install    # builds one binary and puts it in ~/.local/bin
workstream      # opens http://localhost:4400
```

Then add a source of workflows, such as `git@github.com:LinuxAd/workstream-workflows.git`, and run **Take the tour**.

## How it works

A workflow is a YAML file in a git repo of your own. Its steps form a graph:

| Step | What it does |
|---|---|
| **Agent** | Runs Claude Code, or another command-line harness, on a prompt |
| **Command** | Runs a shell script, such as your tests |
| **Handoff** | Stops for you to read, edit, approve or send back |
| **For each** | Loops over a list and triggers another workflow for each item |

```yaml
name: Write a changelog
category: work
workspace: repo
steps:
  - id: draft
    type: agent
    prompt: Summarise the commits since the last tag in CHANGELOG.md, for users.
    produces: [CHANGELOG.md]
  - id: approve
    type: handoff
    message: Edit it directly, or send it back with comments.
    revise: draft
  - id: check
    type: shell
    run: npx markdownlint-cli CHANGELOG.md
    on_fail: { retry: draft }
```

Steps pass their results on, run in parallel when they can, and loop back to an agent when a check fails. An agent that is truly stuck can ask you a question and carry on in the same session.

Workflows can be made in the visual builder, written by hand, or drafted by Claude from a description. An optional `category` (`wellness`, `gaming`, `programming`, `work`, `life advice`, `brainstorming` or `problem solving`) adds a coloured label to the workflow and its runs and can be searched in the library. Runs keep the category from their launch-time workflow snapshot; workflows without one stay uncategorised. [The authoring guide](internal/workflow/authoring.md) covers the whole format.

## Where things are

| | |
|---|---|
| Settings | `~/.workstream/config.yaml` |
| Run history and logs | `~/.workstream/runs/` |
| Worktrees for runs on existing repos | `~/.workstream/worktrees/` |
| New projects | Your projects folder, set in Settings |

Set `WORKSTREAM_HOME` to keep this somewhere else.

On a running step, **Inspect live processes** shows the current process tree, PIDs, elapsed times and command lines. It refreshes while open and can help locate a command that has stopped making progress, including with harnesses that do not stream tool calls. A quiet-output timer is a clue, not proof of a stall. Process snapshots are not saved, and command arguments can contain private information. See the [debugging guide](docs/DEBUGGING.md) for run state, activity and telemetry.

## Other harnesses

Any program that takes a prompt and prints an answer can run agent steps. Add it in Settings, or in `config.yaml`:

```yaml
harnesses:
  codex:
    command: [codex, exec, --sandbox, workspace-write, "-"]
```

Use it with `harness: codex` on a step, make it the default, or choose it when you start a run. The harness and model choices at the start apply to agent steps that do not name their own; blank fields keep the workflow and Settings defaults, except that switching harness with a blank model clears the workflow model. Claude Code steps also show tool calls, costs and blocked actions, and can resume a session. Other harnesses show plain output, and are sent the earlier work again when they need to continue. A command receives the selected model only if its arguments contain `{{model}}`, except for the harness named `pi`, described below.

When an agent stops, **Continue** lets you choose another harness or model. Choices persist for that step, or optionally for future agent attempts throughout the run, overriding explicit workflow settings without editing the workflow or changing attempts already running. Cross-harness continuation sends the task and recent output (or bounded activity if there is no output) as history, not conversation memory. Sessions are resumed or forked only when owned by the selected harness and still current. Permission rules can differ between harnesses: in particular, another harness may not enforce a step's `read` restriction.

### Pi

Choose **pi** from the suggestions in Settings, or add `pi: { command: [pi, -p] }`. Log in to a provider and pick a default model in Pi first. Changing provider later, to OpenRouter for example, is done in Pi and needs no change here.

- A non-empty model at Start, in the workflow, or in Continue is passed as `--model <model>`. Use Pi's provider-specific model identifiers; an invalid identifier fails the step through Pi's normal error path. Pi uses its own default only when no workflow, step or Settings model applies. Claude shorthand models can resolve to an unintended Pi provider. A custom Pi command with `{{model}}` keeps that placeholder instead, with no extra flag.
- `effort` and `budget_usd` are ignored. `permissions` is ignored too: Pi never asks before acting, so **even a `read` step can change files and run commands**.

## Terminal

The terminal button on a run opens its folder, so you can look around or run commands yourself. On a Claude Code step, **Take over in terminal** opens the agent's conversation there instead. Both use the app your Mac opens `.command` files with, or [Herdr](https://herdr.dev) if you choose it in Settings.

With Herdr selected, new runs open their own spaces automatically, with one read-only pane per step. Watch live harness and shell output there, including later attempts in the same pane. Workflows with a `foreach` step skip their own space; the runs they launch still get spaces unless they also orchestrate other runs. Closing a pane doesn't stop the run. **Take over in terminal** still opens a separate tab.

## Safety

- The server listens on 127.0.0.1 only, and rejects requests from other sites.
- Claude Code steps use its `auto` permission mode unless a workflow says otherwise: routine work goes ahead and risky actions are blocked. Blocked actions are listed on the step.
- Runs on an existing repo use a separate worktree and branch by default.
- Workflows can run shell commands. Read any that you did not write before running them.

## Local usage telemetry

Settings can opt in to coarse local usage counts and an optional fixed-choice “What’s missing?” response. Nothing is sent anywhere automatically. Inspect, export or clear the counts in Settings; turning collection off keeps them until cleared. Workflow names, content, paths, identifiers and timestamps are not collected. The [specification](docs/SPEC.md#local-usage-telemetry) describes the counters and their limits.

## Development

```sh
make test       # Go and frontend tests
make run        # build and start
make dev        # frontend with live reload, beside a running server
workstream validate workflows/*.yaml
```

The design, and the reasons behind it, are in [docs/SPEC.md](docs/SPEC.md).
