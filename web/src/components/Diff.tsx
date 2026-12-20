import { useState } from "react";
import type { Change } from "../lib/api";

function Lines({ diff }: { diff: string }) {
  let a = 0;
  let b = 0;
  return (
    <pre className="diff">
      {diff.split("\n").map((l, i) => {
        const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)/.exec(l);
        if (hunk) {
          a = +hunk[1];
          b = +hunk[2];
          return (
            <span key={i} className="hunk">
              {l.replace(/^@@.*?@@ ?/, "") || "⋯"}
            </span>
          );
        }
        const kind = l[0] === "+" ? "add" : l[0] === "-" ? "del" : "";
        if (l[0] === "\\" || (l === "" && i === diff.split("\n").length - 1)) return null;
        const no = kind === "del" ? a++ : b++;
        if (!kind) a++;
        return (
          <span key={i} className={kind}>
            <i>{no}</i>
            {l || " "}
          </span>
        );
      })}
    </pre>
  );
}

export function Changes({ changes }: { changes: Change[] }) {
  const [open, setOpen] = useState<Record<string, boolean>>({});
  const total = changes.reduce((n, c) => n + c.added + c.deleted, 0);
  return (
    <div className="changes">
      {changes.map((c, i) => {
        // Large change sets start folded, apart from the first few files.
        const shown = open[c.path] ?? (total < 600 ? c.added + c.deleted < 400 : i < 3 && c.added + c.deleted < 200);
        return (
          <details key={c.path} open={shown} onToggle={(e) => setOpen((o) => ({ ...o, [c.path]: (e.target as HTMLDetailsElement).open }))}>
            <summary>
              <span className={`change ${c.status}`}>{c.status}</span>
              <code>{c.path}</code>
              <span className="counts">
                {c.added > 0 && <span className="plus">+{c.added}</span>} {c.deleted > 0 && <span className="minus">−{c.deleted}</span>}
              </span>
            </summary>
            {shown && (c.binary ? <p className="muted pad">Binary file</p> : c.diff ? <Lines diff={c.diff} /> : <p className="muted pad">Empty file</p>)}
          </details>
        );
      })}
    </div>
  );
}
