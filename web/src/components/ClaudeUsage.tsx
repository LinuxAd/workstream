import { RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { get, post, type ClaudeLimitWindow, type ClaudeUsage, type ClaudeUsageResponse } from "../lib/api";
import { ago } from "../lib/format";
import { useLoad, useStore } from "../lib/store";
import { Button, StatusBadge } from "./ui";

export interface NamedWindow {
  key: string;
  label: string;
  window: ClaudeLimitWindow;
}

const windowLabels: Record<string, string> = { five_hour: "5-hour session", seven_day: "Weekly", current: "Current window" };

function labelFor(key: string): string {
  if (windowLabels[key]) return windowLabels[key];
  const nice = key.replace(/^seven_day_/, "Weekly · ").replace(/_/g, " ");
  return nice.charAt(0).toUpperCase() + nice.slice(1);
}

export function claudeUsageWindows(usage: ClaudeUsage): NamedWindow[] {
  const out: NamedWindow[] = [];
  if (usage.five_hour) {
    out.push({ key: "five_hour", label: labelFor("five_hour"), window: usage.five_hour });
  }
  if (usage.seven_day) {
    out.push({ key: "seven_day", label: labelFor("seven_day"), window: usage.seven_day });
  }
  if (usage.windows) {
    for (const key of Object.keys(usage.windows).sort()) {
      out.push({ key, label: labelFor(key), window: usage.windows[key] });
    }
  }
  if (out.length === 0 && usage.utilization !== undefined) {
    const key = usage.rate_limit_type || "current";
    out.push({
      key,
      label: labelFor(key),
      window: { utilization: usage.utilization, resets_at: usage.resets_at },
    });
  }
  return out;
}

export function pct(utilization: number): number {
  return Math.round(Math.max(0, Math.min(1, utilization)) * 100);
}

/** Whether a window has started again since it was reported, so its figure no longer holds. */
export function hasReset(w: ClaudeLimitWindow, nowMs = Date.now()): boolean {
  return !!w.resets_at && w.resets_at * 1000 <= nowMs;
}

export function formatReset(resetsAt?: number, nowMs = Date.now()): string {
  if (!resetsAt) return "";
  const diffSec = Math.round(resetsAt - nowMs / 1000);
  if (diffSec <= 0) return "Reset passed";
  const mins = Math.floor(diffSec / 60);
  const hours = Math.floor(mins / 60);
  const days = Math.floor(hours / 24);
  if (days >= 1) return `Resets in ${days}d ${hours % 24}h`;
  if (hours >= 1) return `Resets in ${hours}h ${mins % 60}m`;
  return `Resets in ${Math.max(1, mins)}m`;
}

function statusInfo(status?: string): { badge: "succeeded" | "failed"; text: string } | null {
  switch (status) {
    case "allowed":
      return { badge: "succeeded", text: "Allowed" };
    case "allowed_warning":
      return { badge: "failed", text: "Near limit" };
    case "rejected":
      return { badge: "failed", text: "Limit reached" };
    default:
      return null;
  }
}

const checked = "claude-usage-checked";

/** The latest figures, kept in step wherever they are shown. */
function useClaudeUsage() {
  const res = useLoad(() => get<ClaudeUsageResponse>("/claude/usage"), []);
  const { reload } = res;
  useEffect(() => {
    const id = window.setInterval(reload, 60_000);
    window.addEventListener(checked, reload);
    return () => {
      window.clearInterval(id);
      window.removeEventListener(checked, reload);
    };
  }, [reload]);
  return res;
}

export function ClaudeUsagePanel() {
  const res = useClaudeUsage();
  const data = res.data;
  const usage = data?.usage ?? null;
  const windows = usage ? claudeUsageWindows(usage) : [];
  const status = statusInfo(usage?.status);

  return (
    <section className="panel claude-usage">
      <h2>Claude Code usage &amp; limits</h2>
      {res.error && <p className="minus">{res.error}</p>}
      {!res.error && data && !data.installed && (
        <p className="muted">Claude Code is not installed, or is not on the PATH.</p>
      )}
      {!res.error && data && !usage && data.installed && (
        <p className="muted">No usage data yet. Workstream updates this automatically from Claude Code rate-limit events during runs. Use Check now at the top of the page to ask for it.</p>
      )}
      {usage && (
        <>
          <div className="usage-meta">
            {status && <StatusBadge status={status.badge}>{status.text}</StatusBadge>}
            <span className="muted">Updated {new Date(usage.updated_at).toLocaleString()}</span>
          </div>
          {windows.length > 0 && (
            <div className="usage-list">
              {windows.map((w) => {
                const p = pct(w.window.utilization);
                const high = p >= 85 || usage.status === "rejected" || usage.status === "allowed_warning";
                const reset = formatReset(w.window.resets_at);
                return (
                  <div key={w.key} className="usage-row">
                    <div className="usage-label">
                      <span>{w.label}</span>
                      <strong>{p}%</strong>
                    </div>
                    <div className="usage-meter" role="progressbar" aria-valuenow={p} aria-valuemin={0} aria-valuemax={100} aria-label={w.label}>
                      <span className={high ? "high" : undefined} style={{ width: `${p}%` }} />
                    </div>
                    {reset && <span className="usage-reset muted">{reset}</span>}
                  </div>
                );
              })}
            </div>
          )}
          {(usage.is_using_overage || (usage.overage_status && usage.overage_status !== "allowed")) && (
            <p className="muted">
              {usage.is_using_overage ? "Using extra usage / overage." : `Extra usage status: ${usage.overage_status}.`}
              {usage.overage_resets_at ? ` ${formatReset(usage.overage_resets_at)}.` : ""}
            </p>
          )}
        </>
      )}
    </section>
  );
}

/** A line above every page. The figures are only as fresh as the last Claude Code step. */
export function ClaudeUsageBanner() {
  const { data } = useClaudeUsage();
  const { attempt } = useStore();
  const [busy, setBusy] = useState(false);
  if (!data?.installed) return null;

  const { usage } = data;
  const windows = usage ? claudeUsageWindows(usage) : [];
  const check = async () => {
    setBusy(true);
    await attempt(() => post("/claude/usage"));
    window.dispatchEvent(new Event(checked));
    setBusy(false);
  };
  return (
    <div className="usage-banner" role="region" aria-label="Claude Code usage and limits">
      <Link to="/settings">Claude usage</Link>
      {usage?.status === "rejected" && !hasReset({ utilization: 1, resets_at: usage.resets_at }) && <b className="minus">Limit reached</b>}
      {windows.map((w) => {
        const reset = hasReset(w.window);
        const p = pct(w.window.utilization);
        return (
          <span key={w.key} className="usage-item">
            {w.label}
            <span className="usage-meter">
              <span className={p >= 85 ? "high" : undefined} style={{ width: reset ? 0 : `${p}%` }} />
            </span>
            {reset ? "has reset" : <b className={p >= 85 ? "minus" : undefined}>{p}%</b>}
            {!reset && <span className="muted">{formatReset(w.window.resets_at).toLowerCase()}</span>}
          </span>
        );
      })}
      <span className="muted usage-age">{usage ? `As of ${ago(usage.updated_at)}` : "No figures yet"}</span>
      <Button kind="quiet" icon={RefreshCw} disabled={busy} onClick={check} tip="Asks Claude Haiku for a one-word reply, which uses a little of your limit">
        {busy ? "Checking" : "Check now"}
      </Button>
    </div>
  );
}
