import type { Attempt } from "./api";

export function duration(from: string, to?: string, now = Date.now()): string {
  const s = Math.max(0, Math.round(((to ? Date.parse(to) : now) - Date.parse(from)) / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${s % 60}s`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}

export function ago(at: string, now = Date.now()): string {
  const s = (now - Date.parse(at)) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  if (s < 7 * 86400) return `${Math.floor(s / 86400)}d ago`;
  return new Date(at).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });
}

export const money = (usd: number) => (usd < 0.01 ? "<$0.01" : `$${usd.toFixed(2)}`);

const compact = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });

/** An attempt's token total, and the breakdown that explains its cost. Undefined when none were recorded. */
export function tokens(a: Attempt): { total: string; help: string } | undefined {
  const [input, output, read, written] = [a.input_tokens ?? 0, a.output_tokens ?? 0, a.cache_read_tokens ?? 0, a.cache_creation_tokens ?? 0];
  const total = input + output + read + written;
  if (!total) return undefined;
  const n = (v: number) => v.toLocaleString("en");
  const help = `Input ${n(input)} · output ${n(output)} · cache read ${n(read)} · cache creation ${n(written)}. Cache reads cost much less than other tokens.`;
  // Its cost has the same scope: see "Tokens and cost" in docs/SPEC.md.
  const resumed = a.harness === "claude" ? " If this attempt continued a session, its tokens and cost can include earlier attempts." : "";
  return { total: `${compact.format(total)} tokens`, help: help + resumed };
}

export const plural = (n: number, one: string, many = one + "s") => `${n} ${n === 1 ? one : many}`;

export function slug(s: string, words = 5): string {
  const skip = new Set(["a", "an", "the", "that", "which", "to", "of", "for", "my", "me", "and", "with", "in", "is", "i", "want"]);
  const parts = s.toLowerCase().replace(/['’]/g, "").split(/[^a-z0-9]+/).filter(Boolean);
  const kept = parts.filter((p) => !skip.has(p));
  return (kept.length ? kept : parts).slice(0, words).join("-").slice(0, 40).replace(/-$/, "");
}

/** Shortens a path under the home folder. */
export const tilde = (p: string) => p.replace(/^\/(Users|home)\/[^/]+(?=\/|$)/, "~");

// Colour codes are noise in a log that is not a terminal.
export const stripAnsi = (s: string) => s.replace(/\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07/g, "").replace(/^.*\r(?=.)/, "");
