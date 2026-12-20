import { Ban, Check, CircleDashed, Hand, LoaderCircle, type LucideIcon, MinusCircle, Repeat, Sparkles, SquareTerminal, X } from "lucide-react";
import { type ButtonHTMLAttributes, type ReactNode, useEffect, useRef, useState } from "react";
import { type Category, categoryLabels, type Field, type Status, type StepType } from "../lib/api";
import { byCategory } from "../lib/category";
import { tip as tipProps } from "./Tips";

export const stepIcon: Record<StepType, LucideIcon> = { agent: Sparkles, shell: SquareTerminal, handoff: Hand, foreach: Repeat };
export const stepNoun: Record<StepType, string> = { agent: "Agent", shell: "Command", handoff: "Handoff", foreach: "For each" };

const statuses: Record<Status, [LucideIcon, string]> = {
  pending: [CircleDashed, "Not started"],
  running: [LoaderCircle, "Running"],
  waiting: [Hand, "Your turn"],
  succeeded: [Check, "Done"],
  failed: [X, "Failed"],
  skipped: [MinusCircle, "Skipped"],
  cancelled: [Ban, "Cancelled"],
};

export const statusText = (s: Status) => statuses[s][1];

export function StatusIcon({ status, size = 16 }: { status: Status; size?: number }) {
  const [Icon, label] = statuses[status];
  return <Icon size={size} className={`status-icon ${status}`} aria-label={label} />;
}

export function StatusBadge({ status, children }: { status: Status; children?: ReactNode }) {
  return (
    <span className={`badge ${status}`}>
      <StatusIcon status={status} size={13} />
      {children ?? statusText(status)}
    </span>
  );
}

function CategoryBadge({ category }: { category?: Category }) {
  return (
    <span className="badge category-badge" data-category={category}>
      {category ? categoryLabels[category] : "Uncategorised"}
    </span>
  );
}

/** Lists items under a heading for each category, or with no heading when none of them has one. */
export function CategoryGroups<T>({ items, categoryOf, children }: { items: T[]; categoryOf: (item: T) => string | undefined; children: (items: T[]) => ReactNode }) {
  const groups = byCategory(items, categoryOf);
  if (!groups.some((g) => g.category)) return children(items);
  return groups.map((g) => (
    <div key={g.category ?? ""} className="category-group">
      <h3>
        <CategoryBadge category={g.category} />
      </h3>
      {children(g.items)}
    </div>
  ));
}

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  kind?: "primary" | "turn" | "quiet" | "danger";
  icon?: LucideIcon;
  /** Help shown on hover. */
  tip?: string;
  /** An async handler shows a spinner and blocks a second click until it settles. */
  onClick?: (e: React.MouseEvent<HTMLButtonElement>) => unknown;
}

export function Button({ kind, icon: Icon, children, onClick, className = "", disabled, tip, ...rest }: ButtonProps) {
  const [busy, setBusy] = useState(false);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => void (alive.current = false);
  }, []);
  const click = async (e: React.MouseEvent<HTMLButtonElement>) => {
    const r = onClick?.(e);
    if (r instanceof Promise) {
      setBusy(true);
      await r.finally(() => alive.current && setBusy(false));
    }
  };
  return (
    <button type="button" {...tipProps(tip)} {...rest} className={`button ${kind ?? ""} ${children ? "" : "icon-only"} ${className}`} disabled={disabled || busy} aria-busy={busy} onClick={click}>
      {busy ? <LoaderCircle size={15} className="spin" /> : Icon && <Icon size={15} />}
      {children}
    </button>
  );
}

export function Dialog({ title, children, onClose, wide }: { title: string; children: ReactNode; onClose: () => void; wide?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const d = ref.current!;
    if (!d.open) d.showModal();
    // showModal focuses the close button, as it comes first.
    d.querySelector<HTMLElement>("input, textarea, select, footer .primary")?.focus();
  }, []);
  return (
    <dialog
      ref={ref}
      className={wide ? "wide" : ""}
      aria-label={title}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
    >
      <header>
        <h2>{title}</h2>
        <Button kind="quiet" icon={X} aria-label="Close" onClick={onClose} />
      </header>
      {children}
    </dialog>
  );
}

/** A button that asks for a second click before doing something that cannot be undone. */
export function ConfirmButton({ children, confirm, onClick, ...rest }: ButtonProps & { confirm: string }) {
  const [armed, setArmed] = useState(false);
  useEffect(() => {
    if (!armed) return;
    const t = setTimeout(() => setArmed(false), 4000);
    return () => clearTimeout(t);
  }, [armed]);
  return (
    <Button
      {...rest}
      kind={armed ? "danger" : rest.kind}
      onClick={(e) => {
        if (!armed) return setArmed(true);
        setArmed(false);
        return onClick?.(e);
      }}
    >
      {armed ? confirm : children}
    </Button>
  );
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <h3>{title}</h3>
      {children}
    </div>
  );
}

export function Failure({ children }: { children: ReactNode }) {
  return (
    <div className="failure" role="alert">
      {children}
    </div>
  );
}

/** Shown when a whole page cannot load. */
export function PageFailure({ children }: { children: ReactNode }) {
  return (
    <Empty title="This page could not be opened">
      <p>{children}</p>
      <a href="/">Go to your runs</a>
    </Empty>
  );
}

export function Tabs<T extends string>({ tabs, value, onChange, label }: { tabs: [T, ReactNode, string?][]; value: T; onChange: (v: T) => void; label: string }) {
  return (
    <div className="tabs" role="tablist" aria-label={label}>
      {tabs.map(([id, text, tip]) => (
        <button key={id} {...tipProps(tip)} type="button" role="tab" aria-selected={id === value} onClick={() => onChange(id)}>
          {text}
        </button>
      ))}
    </div>
  );
}

export function Switch({ checked, onChange, children, tip }: { checked: boolean; onChange: (v: boolean) => void; children: ReactNode; tip?: string }) {
  return (
    <label className="switch" {...tipProps(tip)}>
      <input type="checkbox" role="switch" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      <span>{children}</span>
    </label>
  );
}

/** A labelled control. Use help for what everyone should read, and tip for the rest. */
export function Labelled({ label, help, tip, required, children }: { label: string; help?: ReactNode; tip?: string; required?: boolean; children: ReactNode }) {
  return (
    <label className="labelled" {...tipProps(tip)}>
      <span className="label">
        {label}
        {required && <span className="required"> (required)</span>}
      </span>
      {children}
      {help && <span className="help">{help}</span>}
    </label>
  );
}

/** Renders a workflow's inputs or a handoff's form. */
export function FieldForm({ fields, values, onChange, autoFocus }: { fields: Field[]; values: Record<string, string>; onChange: (id: string, v: string) => void; autoFocus?: boolean }) {
  return fields.map((f, i) => {
    const v = values[f.id] ?? f.default ?? "";
    if (f.type === "boolean") {
      return (
        <div key={f.id} className="labelled">
          <Switch checked={v === "true"} onChange={(c) => onChange(f.id, String(c))}>
            {f.label}
          </Switch>
          {f.help && <span className="help">{f.help}</span>}
        </div>
      );
    }
    const common = { value: v, placeholder: f.placeholder, autoFocus: autoFocus && i === 0 };
    return (
      <Labelled key={f.id} label={f.label} help={f.help} required={f.required}>
        {f.type === "text" ? (
          <AutoTextarea {...common} rows={3} onChange={(e) => onChange(f.id, e.target.value)} />
        ) : f.type === "select" ? (
          <select value={v} onChange={(e) => onChange(f.id, e.target.value)}>
            {!f.default && <option value="">Choose…</option>}
            {f.options?.map((o) => <option key={o}>{o}</option>)}
          </select>
        ) : (
          <input {...common} type={f.type === "number" ? "number" : "text"} step="any" onChange={(e) => onChange(f.id, e.target.value)} />
        )}
      </Labelled>
    );
  });
}

/** A text area that grows with its content. */
export function AutoTextarea(props: React.TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea {...props} className={`auto ${props.className ?? ""}`} />;
}
