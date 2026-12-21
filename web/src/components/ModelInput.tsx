import { type InputHTMLAttributes, useId } from "react";
import type { ModelChoice } from "../lib/harness";

/** A model name, with suggestions. Any other name can be typed. */
export function ModelInput({ choices, ...props }: { choices: ModelChoice[] } & Omit<InputHTMLAttributes<HTMLInputElement>, "list">) {
  const id = useId();
  return (
    <>
      <input {...props} list={id} spellCheck={false} />
      <datalist id={id}>
        {choices.map((c) => (
          <option key={c.value} value={c.value} label={c.label} />
        ))}
      </datalist>
    </>
  );
}
