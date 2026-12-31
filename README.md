# Workstream

Build and run workflows of Claude Code sessions, shell commands and **handoffs**: the points where work stops and waits for you.

- **Repeat a task.** Describe it once in YAML, then run it with different inputs.
- **Grow an idea.** Start with a sentence and finish with a working, tested project, deciding only what needs deciding.

Everything runs on your machine, using your existing Claude Code login, `CLAUDE.md` and permission rules. Claude Code steps start without your MCP servers and skills, to save context; add `integrations: true` to a step or to `defaults` to load them.

## Start

You need Go 1.27+, Node 22.12+ (an nvm copy is found automatically), git and [Claude Code](https://claude.com/claude-code).

```sh
make install    # builds one binary and puts it in ~/.local/bin
workstream      # opens http://localhost:4400
```

Then add a source of workflows, such as `git@github.com:LinuxAd/workstream-workflows.git`, and run **Take the tour**.

To open Workstream on another device, run `workstream --lan` and open one of the network addresses printed in the terminal. Sign in with the username `workstream` and the password printed for that launch. To use the same password across launches, set `lan_password: "your password"` in `~/.workstream/config.yaml` (or in `config.yaml` under `WORKSTREAM_HOME`); keep the file private. An empty or absent password generates a fresh one each launch. Restart Workstream after changing it. Network access is unencrypted, including the password: use it only on a network you trust, and do not expose the port to the internet. The server listens on all IPv4 interfaces; restart it if its network addresses change. Local access and terminal commands still work without a password.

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

Workflows can be made in the visual builder, written by hand, or drafted from a description. **Draft with AI** and **Change with AI** use the harness and model from Settings unless you override them for that request. If you switch harnesses and leave the model blank, the chosen harness uses its own default. These choices don't set the agents that will run the workflow.

An optional `category` (`wellness`, `gaming`, `programming`, `work`, `life advice`, `brainstorming` or `problem solving`) groups the workflow and its runs under a coloured heading and can be searched in the library. Runs keep the category from their launch-time workflow snapshot; workflows without one stay uncategorised. [The authoring guide](internal/workflow/authoring.md) covers the whole format.

Pin any run from the **Runs** list or the run page to keep it in a **Pinned** section above **Finished** so it does not drop past the finished-history display limit as newer runs complete.

## Shared context

A workflow can list files that every agent step is given, so facts and rules live in one place instead of in prompts:

```yaml
context:
  - ~/notes/about-me.md
```

They are read when a run starts, so edits reach the next run.

## Learning from your corrections

If you ask for changes during a run, an agent reads your requests once it succeeds and suggests edits to the workflow and its context files, so that you do not have to ask again. If you sent a report back with "Always start with a summary. The March figures are late", it might suggest that the writing step and the later review step both expect a summary, and leave March alone.

Suggestions appear under **Improvements** on the run, each with your words and a diff. **Apply** makes the edits and **Dismiss** leaves the files as they are. Nothing is edited before you apply it, and nothing is committed: workflow edits wait on the **Workflows** page. For older runs, choose **Look for improvements** there.

It uses the agent that acted on your request, and gives it only the context files that agent's harness has already had in that run. The cost counts towards the run's spending cap. Runs decided by Yolo mode alone have nothing to learn from.

## Where things are

| | |
|---|---|
| Settings | `~/.workstream/config.yaml` |
| Claude Code usage | `~/.workstream/claude-usage.json` |
| Run history and logs | `~/.workstream/runs/` |
| Worktrees for runs on existing repos | `~/.workstream/worktrees/` |
| New projects | Your projects folder, set in Settings |

Set `WORKSTREAM_HOME` to keep this somewhere else.

On a running step, **Inspect live processes** shows the current process tree, PIDs, elapsed times and command lines. It refreshes while open and can help locate a command that has stopped making progress, including with harnesses that do not stream tool calls. A quiet-output timer is a clue, not proof of a stall. Process snapshots are not saved, and command arguments can contain private information. See the [debugging guide](docs/DEBUGGING.md) for run state, activity and telemetry.

## Worktree setup

A fresh worktree has no git-ignored files, so agents would spend time and tokens restoring `.env`, `node_modules` or `.venv`. Commit an executable script called `.worktree-setup` at the root of your repo and Workstream runs it as the first step of every run in a new worktree, before any agent starts. Keep the lines you need:

```sh
#!/usr/bin/env bash
set -euo pipefail

# WORKSPACE_REPO is the repo the worktree was made from.
if [ -f "$WORKSPACE_REPO/.env" ]; then cp "$WORKSPACE_REPO/.env" .env; fi
npm ci
uv sync    # recreate a .venv, do not copy it: it holds absolute paths
```

On macOS, `rm -rf node_modules && cp -Rc "$WORKSPACE_REPO/node_modules" node_modules` is a quick, space-saving alternative to `npm ci` when the lockfile has not changed.

- Commit it (`chmod +x .worktree-setup` first): worktrees start from your last commit. A script that fails, or is not executable, stops the run with its log on the step.
- Everything it creates should be git-ignored. Anything else shows up in the run's changes, and stops its worktree being deleted.
- Parallel **for each** runs each run it at the same time, so keep heavy installs in mind.
- It does not run when you work in place.

## Other harnesses

Any program that takes a prompt and prints an answer can run agent steps. Add it in Settings, or in `config.yaml`:

```yaml
harnesses:
  codex:
    command: [codex, exec, --sandbox, workspace-write, "-"]
```

Commands expand `{{model}}`, `{{effort}}`, and `{{prompt}}` when present. To also declare metadata such as label, suggested models, supported efforts, permissions, or a terminal `take_over` command (`{{session}}`), place a YAML manifest in `$WORKSTREAM_HOME/harnesses/` (see `internal/harness/plugins/` for the built-in `claude.yaml` and `pi.yaml` format).

Use it with `harness: codex` on a step, make it the default, or choose it when you start a run. The harness and model choices at the start apply to agent steps that do not name their own; blank fields keep the workflow and Settings defaults, except that switching harness with a blank model clears the workflow model. Claude Code and [Pi](#pi) steps also show tool calls, tokens, costs and the models that answered (even after the step or run finishes), and can resume a session. Other harnesses show plain output, and are sent the earlier work again when they need to continue. A command receives the selected model only if its arguments contain `{{model}}`.

To see why a step was expensive or cheap, point at the token count in its header: it splits into input, output, cache read and cache creation tokens. `workstream show <run> --json` has the same numbers.

For workflows with a **for-each** step, Start also offers an optional harness and model override for the run and all its descendants, including steps that pin their own settings. Leave both blank to keep workflow choices. Entering a model alone selects the displayed default harness. An empty model uses the chosen harness's default; command harnesses only receive models through `{{model}}` and may not enforce child permission settings. Starting again from a run restores its launch selection.

When an agent stops, **Continue** lets you choose another harness or model. If Claude Code hits a usage or rate limit, choose **Continue** on the failed step and select **Pi** or another configured harness. Workstream does not switch automatically. Choices persist for that step, or optionally for future agent attempts throughout the run, overriding explicit workflow settings without editing the workflow or changing attempts already running. Cross-harness continuation sends the task and recent output (or bounded activity if there is no output) as history, not conversation memory. Sessions are resumed or forked only when owned by the selected harness and still current. Permission rules can differ between harnesses: in particular, another harness may not enforce a step's `read` restriction.

### Pi

[Pi](https://github.com/earendil-works/pi) is built in, like Claude Code. Log in to a provider and pick a default model in Pi first, then use `harness: pi`, make it the default, or choose it when you start a run. Steps show tool calls, tokens, cost and the models that answered, and **Continue**, **Request changes** and `session:` carry on the same Pi conversation.

Workflows usually ask for `haiku`, `sonnet` or `opus`. Say in Settings which Pi model to use for each, or in `config.yaml`:

```yaml
pi_models:
  haiku: openrouter/auto-code@low
  sonnet: openrouter/auto-code@medium
  opus: openrouter/auto-code@high
```

These use [OpenRouter's routers](https://openrouter.ai/docs/guides/routing/routers), which pick a model for you:

| Model | What it does |
|---|---|
| `openrouter/auto-code` | Picks a model each turn, tuned for coding |
| `openrouter/auto` | Picks a model each turn, for general work |
| `openrouter/pareto-code` | Uses the cheapest of the top-scoring coding models |
| `openrouter/free` | Uses a random free model. It can change during a step and quality varies, so keep it for small tasks with checks |

Add `@low`, `@medium` or `@high` to either of the first two to favour cheaper or stronger models. Without one, your OpenRouter account's setting applies. The suffix is Workstream's own, so it works here but not in Pi itself.

To avoid the random pick, list up to three free models under **Free models** in Settings, or as `free_models` in `config.yaml`. Pi then uses the first wherever it would use `openrouter/free`, and moves to the next as soon as one is rate limited:

```yaml
free_models:
  - openrouter/vendor/model:free
```

OpenRouter allows 20 requests a minute across all free models, so only two free agents run at once. Change this with **Free agents at once** (`max_parallel_free`).

- One of those names without a Pi model uses Pi's own default, and the step says so. Any other model, from Start, the workflow, Settings or Continue, is passed to Pi as given, and Pi fails the step if it does not know it.
- When an OpenRouter model returns 429, Workstream waits between one and five minutes and retries it five times before failing (not for a daily limit, and only once below the top of the model ladder). It resumes the session after a partial response where possible; the waits count towards the step's `timeout_minutes`.
- `effort` sets Pi's thinking level.
- `read` is enforced: the agent can only read and search files. It has no shell, so it cannot run `git diff`, and no MCP tools.
- `edit` and `auto` are **not** enforced. Pi never asks before acting, so those steps can change files and run any command.
- `budget_usd` stops the step once Pi's reported cost reaches it.

A harness of your own called `pi` in `config.yaml` replaces the built-in one and works as any other command, except that the model is added as `--model <model>` if the command has no `{{model}}`. The old suggestion, `pi: { command: [pi, -p] }`, is dropped in favour of the built-in.

## Model ladder

A step can start on a cheap agent and move to a stronger one when it fails. List the agents under **Model ladder** in Settings, cheapest first, then use the model `ladder` on a step, in a workflow's `defaults`, as your default model or when starting a run. A step moves up after an error, or when a later check sends its work back, and starts a new conversation each time. See the [specification](docs/SPEC.md#model-ladder).

## Terminal

The terminal button on a run opens its folder, so you can look around or run commands yourself. On a Claude Code or [Pi](#pi) step, **Take over in terminal** opens the agent's conversation there instead. Pi runs there with your own Pi settings, so it may use a different model or provider from the step; press **Continue** afterwards and the agent knows what you said. Both use the app your Mac opens `.command` files with, or [Herdr](https://herdr.dev) if you choose it in Settings.

With Herdr selected, new runs with agent steps open their own spaces automatically, with one read-only pane per agent step. Watch live harness output there, including retries in the same pane. A pane closes when its step succeeds. Workflows with a `foreach` step skip their own space; the runs they launch follow the same rules. Closing a pane doesn't stop the run. **Take over in terminal** still opens a separate tab.

## Command line

With the app running, answer questions and approve handoffs from a terminal, or start runs from a script:

```sh
workstream runs --needs-you            # what is waiting, and at which step
workstream show <run>                  # steps, and what a waiting step asks
workstream start src/add-feature --repo . --input task="Add a --version flag"
workstream answer <run> <step> blue    # a message needs no quotes
workstream approve <run> <step> looks good
workstream revise <run> <step> make it shorter
workstream cancel <run>
```

A `<run>` is its id, or the start or end of it that no other run shares. `runs` and `show` take `--json` for the app's own JSON. The commands use `http://127.0.0.1:4400`; set `WORKSTREAM_URL` for a copy on another port. They exit 1 with one line if the app is not running or refuses, and 2 if used wrongly. A handoff with a form must be approved on the page, so that nobody agrees to default values they have not seen: `approve` refuses, and `show` gives the page's address. `start` cannot run a workflow that makes a new project, because it has no way to name it; start those on the page. In a [Herdr](https://herdr.dev) step pane, an orange banner shows the question and the command to reply with, or the page to open for a form.

## Pi extension

`pi-extension/` lets [Pi](#pi) work with the app through the [command line](#command-line) above, so you can stay in Pi while workflows run. Run `make install` first, since the extension calls `workstream` from your `PATH`, then:

```sh
pi install /path/to/this/repo/pi-extension
```

It adds:

- **A footer**, such as `WS: 2 active · 1 needs you`, refreshed every 15 seconds. It disappears while the app is not running.
- **`/ws`**: pick a run (those that need you first), read what it asks, then answer, approve, ask for changes or open it in the browser.
- **Tools** for the model: `workstream_runs` and `workstream_show` read. `workstream_start` and `workstream_resolve` (approve, revise or answer) show you what the step asks and the whole message they will send, or the whole of what they will start, and wait for your yes. They refuse if the step changed while you were deciding, if your terminal is too short to show all of it, and in `pi -p` and `--mode json`, where nobody can say yes. A handoff with a form is approved on the page.

The confirmation guards these tools only. An agent with a shell can run `workstream` itself, so it is not a security boundary.

It uses `http://127.0.0.1:4400`, or `WORKSTREAM_URL`.

## Scheduled runs

On a workflow's **Start** page, change **When to run** to **Once, later** or **Cron schedule** and enter a time or 5-field cron expression (such as `0 9 * * 1-5`). Workstream saves the launch options and always starts scheduled runs in Yolo mode. Review the workflow and its shell commands before scheduling it.

Cron schedules use `minute hour day month weekday` in the Workstream server's local time. Existing daily schedules keep their time and appear as cron expressions. The browser can be closed, but the server has to be running to launch a run. When it comes back, it makes one launch attempt per overdue schedule, not one for every missed occurrence. A launch is skipped while the schedule's previous run is unfinished. A workflow that makes a new project adds the date to the folder name when the name is already used. Without a spending cap, each launch can spend without limit. See upcoming launches, the last run, any launch error or skip, and cancel schedules on the **Runs** page.

## Yolo mode

Turn on **Yolo mode** when starting a run, or enable it on a running or waiting run. An independent agent reviews handoffs, fills their fields, requests changes when needed and answers agent questions instead of asking you. The choice also applies to active and future child runs. Decisions and their reasoning are recorded in the run. It cannot be switched off for that run. In Settings you can choose a harness and model for these decisions, such as a cheaper one; otherwise each step's own agent is used. An unusable reply is asked for once more.

Yolo mode can make consequential decisions without you and adds agent cost. It does not change harness permissions, invent credentials or guarantee success: invalid decisions, unavailable information, agent errors and repeated decision loops fail the run. Review workflows and their shell commands before using it.

## Spending caps

Give a run a **Spending cap** on the Start page, or set a default in Settings. It covers the run and its child runs, at API prices. Once it is reached no further agent starts and the step fails; raise the cap on the run page, then **Continue**. Steps running side by side can overshoot it, and command harnesses report no cost, so it cannot see them.

## Scoreboard

The **Scoreboard** page shows how each model has done across your runs: how often its work held up when something checked it, why it failed, and what each held result cost. Work that nothing checked is counted separately. Deleting a run keeps its scores in `~/.workstream/scores.jsonl`.

### Prometheus and Grafana

`GET /metrics` gives the same figures in the Prometheus format: attempts by outcome, cost, tokens and time for each harness, model and workflow, and runs by status. To read it from another machine, start Workstream with `--lan` and set a long random `metrics_token` in `config.yaml`, then restart. The token can read `/metrics` and nothing else, so the monitoring machine never needs the network password.

```yaml
scrape_configs:
  - job_name: workstream
    authorization: { credentials: <metrics_token> }
    static_configs:
      - targets: ["192.168.1.10:4400"] # use the IP address, not a host name
```

## Compare models

The **Compare** page gives one task to two to six models at once, each in its own worktree from the same commit, and runs your check command on each result. It shows cost, time, tokens and lines changed side by side; mark the best one and it counts on the Scoreboard. Choose **Keep** on a finished contender to commit its changes to the original repository’s current branch without marking it the winner. The checkout must be clean and the changes must apply without conflicts; if a commit hook refuses them, they are undone. One comparison is weak evidence, because results vary between runs.

## Improve Workstream itself

The **Improve** page takes a request for a small change to this app and makes it with one quick agent and no plan. The default agent is cheap (`openrouter/auto-code@low` on Pi); choose another harness or model on the page, such as Claude Code if you do not use Pi. If the tests and a browser check pass, the run waits for you to read the diff. Once you approve, the change is committed to your local `main`, pushed to `origin/main`, and installed. Restart Workstream to use it.

To undo a change, `git revert` it, push the revert, and run `make install`. The workflow needs a clone of this repo in your projects folder, with `main` checked out and in sync with `origin/main`, permission to push to `origin/main`, the chosen harness installed and set up (for the default, Pi configured to use OpenRouter), and Chrome for the browser check. If you sign commits, a passphrase prompt can hold up or fail the **Commit and rebase** step. A failure there goes back to the agent up to twice before the run stops, and you can then rerun the step. For bigger changes, run a normal workflow on the repo.

## Safety

- The server listens on 127.0.0.1 only, and rejects requests from other sites.
- Claude Code steps use its `auto` permission mode unless a workflow says otherwise: routine work goes ahead and risky actions are blocked. Blocked actions are listed on the step. Pi blocks nothing except in `read` steps.
- Runs on an existing repo use a separate worktree and branch by default.
- Workflows can run shell commands. Read any that you did not write before running them.
- A repo's `.worktree-setup` script runs with your user's rights and no permission checks, whichever workflow you start. Read it before running on a repo you do not trust, or work in place.

## Local usage telemetry

Settings can opt in to coarse local usage counts and an optional fixed-choice “What’s missing?” response. Nothing is sent anywhere automatically. Inspect, export or clear the counts in Settings; turning collection off keeps them until cleared. Workflow names, content, paths, identifiers and timestamps are not collected. The [specification](docs/SPEC.md#local-usage-telemetry) describes the counters and their limits.

Separately, a banner on every page shows how much of your Claude Code limits you have used and when they reset, with more in Settings. The figures come from the last Claude Code step Workstream ran, at no extra cost, so they miss anything used elsewhere since. **Check now** asks Claude Haiku for a one-word reply to update them, which uses a little of your limit.

## Development

```sh
make test       # Go and frontend tests
make smoke      # build, then load the main pages in headless Chrome
make run        # build and start
make dev        # frontend with live reload, beside a running server
workstream validate workflows/*.yaml
```

The design, and the reasons behind it, are in [docs/SPEC.md](docs/SPEC.md).
