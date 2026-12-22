import { useState } from "react";
import { Labelled } from "./ui";

export interface Repo {
  name: string;
  path: string;
}

/** A repo from the projects folder, or a path to one elsewhere. */
export function RepoPicker({ repos, value, onChange }: { repos: Repo[]; value: string; onChange: (path: string) => void }) {
  const [other, setOther] = useState(value !== "" && !repos.some((r) => r.path === value));
  return (
    <>
      <Labelled label="Repo to work in" required>
        <select
          value={other ? "other" : value}
          onChange={(e) => {
            setOther(e.target.value === "other");
            onChange(e.target.value === "other" ? "" : e.target.value);
          }}
        >
          <option value="">Choose…</option>
          {repos.map((r) => (
            <option key={r.path} value={r.path}>
              {r.name}
            </option>
          ))}
          <option value="other">Somewhere else…</option>
        </select>
      </Labelled>
      {other && (
        <Labelled label="Path to the repo">
          <input value={value} onChange={(e) => onChange(e.target.value)} placeholder="~/code/my-project" spellCheck={false} />
        </Labelled>
      )}
    </>
  );
}
