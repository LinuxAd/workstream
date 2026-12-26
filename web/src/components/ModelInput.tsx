import { type InputHTMLAttributes, useId } from "react";
import type { ModelChoice } from "../lib/harness";

/** A model name, with suggestions. Any other name can be typed. */
export function ModelInput({ choices, ...props }: { choices: ModelChoice[] } & Omit<InputHTMLAttributes<HTMLInputElement>, "list">) {
  const id = useId();
  const note = choices.find((c) => c.value === String(props.value ?? "").trim())?.note;
  return (
    <>
      <input {...props} list={id} spellCheck={false} />
      <datalist id={id}>
        {choices.map((c) => (
          <option key={c.value} value={c.value} label={c.label} />
        ))}
      </datalist>
      {note && <span className="help" role="status">{note}</span>}
    </>
  );
}
