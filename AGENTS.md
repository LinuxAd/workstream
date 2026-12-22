# Working on Workstream

`docs/SPEC.md` is the source of truth for what the app does and why. When a change alters behaviour, update the spec in the same commit, along with `README.md` and `internal/workflow/authoring.md` where they cover it.

For run failures or apparent stalls, start with `docs/DEBUGGING.md`: it explains the run state, recorded events, live process diagnostics, optional aggregate telemetry and safe inspection of the owner's server.

## Delegation
 - Decide whether to delegate before you read any code.
 - Broad searches (where something is handled, every caller of a function): launch a `scout`.
 - A change that touches more than three files: launch a `worker` with the goal; don't read those files first.
 - Independent parts: one subagent each, launched in parallel.
 - A quick lookup in one file or a one-line edit: do it yourself.
 - Don't redo a subagent's work to check it; read only the lines its report cites.
 - You keep the decisions and write the final answer.

## Finishing a change

Commit and push straight to `main`. This is standing permission from the owner, for this repo only: no branch, pull request or further approval is needed once all of these are true.

1. The change does what was asked and matches the spec.
2. `make test` and `make build` pass.
3. You have started the app and checked the browser output for errors.
4. The diff holds only this change, and nothing private. The repo is public.

If any of them is not true, leave the work uncommitted and say what is missing. If `main` has moved on, rebase and repeat step 2 before pushing. Ask before rewriting anything already pushed.

Follow the style of recent commit messages. Leave out any mention of AI, including `Co-Authored-By` lines.

## Running it safely

The owner's own copy usually runs on port 4400 with its data in `~/.workstream`. Leave both alone, and test with a separate copy:

```sh
WORKSTREAM_HOME=$(mktemp -d) ./workstream --port 4410 --no-open
```

Only stop processes you started.

The starter workflows live in a separate repo, `workstream-workflows`. The permission above does not cover it.
