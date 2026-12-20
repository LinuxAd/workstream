# Debugging Workstream runs

Use the app's run state and recorded activity before guessing why a run is quiet. These are different from the optional **aggregate usage telemetry** described below: aggregate counts cannot identify or diagnose an individual run.

## Safety first

- The owner's server normally listens on `localhost:4400` and uses `~/.workstream`. Inspect it read-only. Do not restart the server, cancel or retry a run, kill a process, change settings, clear telemetry, or edit a run's workspace without the owner's explicit permission. A step can have side effects even when its output is quiet.
- For experiments, start a separate instance with a temporary `WORKSTREAM_HOME` and an unused port. Stop only processes you started. See `AGENTS.md`.
- Run inputs, prompts, logs, workspace paths, process arguments and outputs can contain private information or credentials. Share only the minimum needed; redact before including excerpts in reports or public commits.

## Inspect a run

Set the actual server and run ID (the last part of the run URL):

```sh
BASE=http://localhost:4400
RUN=replace-with-run-id
curl -fsS "$BASE/api/runs/$RUN" | python3 -c '
import json, sys
r = json.load(sys.stdin)
print("run:", r["id"], r["status"], "created:", r["created_at"], "updated:", r["updated_at"])
for name, step in r["steps"].items():
    print("step:", name, step["status"], "attempts:", len(step["attempts"]))
    for i, a in enumerate(step["attempts"]):
        print(" ", i, a["status"], "started:", a.get("started_at"), "finished:", a.get("finished_at"), "error:", a.get("error", ""))
'
```

`updated_at` is the last **run-state** update, not a heartbeat or last activity time. A running step may be waiting for an agent slot, a model response or a command. Check `waiting`, `failed`, questions, handoffs, error text and earlier attempts as well as the current attempt. A later review or check may have sent work back for another attempt.

## Activity and processes

In the run page, select the step and its **Activity** or **Output** tab. The activity view shows how long there has been no recorded output and, on a running attempt, **Inspect live processes**. Open it to see a periodically refreshed process tree, including PIDs, elapsed times and command lines. A quiet timer or a long-running process is a clue, not proof of a stall; look for the specific child and its command before drawing conclusions. Output can be buffered, and custom command harnesses such as `pi -p` do not necessarily stream tool calls.

For scripts or when the browser is unavailable, use the same attempt-specific endpoints. Attempt indexes start at **0**; choose the current one from the run state above, not from the human-facing attempt number.

```sh
STEP=replace-with-step-id
ATTEMPT=0
curl -fsS "$BASE/api/runs/$RUN/steps/$STEP/attempts/$ATTEMPT/events" | python3 -c '
import json, sys
es = json.load(sys.stdin)
print("recorded events:", len(es))
for e in es[-20:]:
    print(e.get("at"), e.get("kind"), e.get("tool", ""), (e.get("text") or e.get("detail") or "")[:500])
'
curl -fsS "$BASE/api/runs/$RUN/steps/$STEP/attempts/$ATTEMPT/processes" | python3 -m json.tool
```

The server's data directory is available read-only via `curl -fsS "$BASE/api/settings" | python3 -c 'import json,sys; print(json.load(sys.stdin)["home"])'`. Use this rather than assuming the debugging shell has the server's `WORKSTREAM_HOME`. Events are recorded under `<home>/runs/<run>/events/<step>.<attempt>.jsonl` (default `~/.workstream`); run state is in the adjacent `run.json`. The events endpoint can return an empty list when none were recorded, including while output is buffered. Event logs are capped; the final notice says when further events are not recorded. Claude Code supplies structured tool calls and results; other command harnesses normally provide only stdout and stderr lines. A missing tool event does not prove no tool is running.

The process endpoint is a **live snapshot**, not history: it returns the current root and descendants for an active attempt, at most 200 entries, with long commands shortened. It can be empty while an attempt is starting, waiting for a slot or finishing, or after it stops. Processes can exit between snapshots; detached or reparented processes may be missing. PIDs are not persisted, can be reused, and must not be acted on based on an old snapshot. A 404 may mean the run, step or attempt is invalid, or that the running server predates the endpoint. A newer source tree or rebuilt binary does not change an already running server. Do not restart the owner's server just to obtain this view.

If the endpoint is unavailable, read-only OS tools such as `lsof` and `ps` can help identify the server and its child process tree. Confirm parentage and timing for the **specific run**, avoid mixing output from another run, and treat process arguments as sensitive. Report the evidence, uncertainty and a proposed remedy; ask before intervening.

## Optional aggregate usage telemetry

Some builds support opt-in local usage telemetry. The telemetry feature is not yet present in every installed build; `GET /api/telemetry` may return 404. When available, Settings controls collection and shows the data; the read-only endpoint returns a version and aggregate `starts` and `counts` maps:

```sh
curl -fsS "$BASE/api/telemetry" | python3 -m json.tool
```

The file is `<home>/telemetry.json` (default `~/.workstream/telemetry.json`); use the server's reported home, not necessarily the debugging shell's environment. Counters record coarse workflow shapes, outcomes, retries and fixed-choice feedback, not run IDs, timestamps, errors, prompts, paths or process history. They can suggest aggregate usage patterns, but cannot establish when, why or which individual run failed. Collection is off by default, disabling it retains existing counts, and writes may be asynchronous. Do not enable collection or clear data to debug a run without permission.
