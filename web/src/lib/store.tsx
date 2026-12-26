import { createContext, type ReactNode, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import { draft, get, type RunSummary, type Update } from "./api";

interface Toast {
  id: number;
  text: string;
  bad: boolean;
}

interface Store {
  runs: RunSummary[] | null;
  online: boolean;
  /** Calls fn for every update. Also called with null after a reconnection, when updates may have been missed. */
  listen: (fn: (u: Update | null) => void) => () => void;
  toast: (text: string, bad?: boolean) => void;
  /** Runs an action and reports any failure. Resolves to whether it worked. */
  attempt: (fn: () => Promise<unknown>, done?: string) => Promise<boolean>;
}

const Ctx = createContext<Store>(null!);
export const useStore = () => useContext(Ctx);

export function StoreProvider({ children }: { children: ReactNode }) {
  const [runs, setRuns] = useState<RunSummary[] | null>(null);
  const [online, setOnline] = useState(true);
  const [toasts, setToasts] = useState<Toast[]>([]);
  const listeners = useRef(new Set<(u: Update | null) => void>());
  const nextToast = useRef(0);

  useEffect(() => {
    const source = new EventSource("/api/events");
    source.onopen = () => {
      setOnline(true);
      get<RunSummary[]>("/runs").then(setRuns, () => setOnline(false));
      listeners.current.forEach((fn) => fn(null));
    };
    source.onerror = () => setOnline(false);
    source.onmessage = (m) => {
      const u: Update = JSON.parse(m.data);
      if (u.run || u.deleted) {
        setRuns((old) => {
          const rest = (old ?? []).filter((r) => r.id !== u.run_id);
          return u.run ? [...rest, u.run].sort((a, b) => b.created_at.localeCompare(a.created_at)) : rest;
        });
      }
      listeners.current.forEach((fn) => fn(u));
    };
    return () => source.close();
  }, []);

  const listen = useCallback((fn: (u: Update | null) => void) => {
    listeners.current.add(fn);
    return () => void listeners.current.delete(fn);
  }, []);

  const toast = useCallback((text: string, bad = false) => {
    const id = nextToast.current++;
    setToasts((t) => [...t, { id, text, bad }]);
    setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), bad ? 9000 : 3500);
  }, []);

  const attempt = useCallback(
    async (fn: () => Promise<unknown>, done?: string) => {
      try {
        await fn();
        if (done) toast(done);
        return true;
      } catch (e) {
        toast((e as Error).message, true);
        return false;
      }
    },
    [toast],
  );

  const value = useMemo(() => ({ runs, online, listen, toast, attempt }), [runs, online, listen, toast, attempt]);
  return (
    <Ctx.Provider value={value}>
      {children}
      <div className="toasts" role="status" aria-live="polite">
        {toasts.map((t) => (
          <button key={t.id} className={t.bad ? "toast bad" : "toast"} onClick={() => setToasts((all) => all.filter((x) => x !== t))}>
            {t.text}
          </button>
        ))}
      </div>
    </Ctx.Provider>
  );
}

/** Loads data, again whenever deps change or reload is called. */
export function useLoad<T>(load: () => Promise<T>, deps: unknown[]) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const turn = useRef(0);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const reload = useCallback(async () => {
    const mine = ++turn.current;
    try {
      const d = await load();
      if (mine === turn.current) {
        setData(d);
        setError(null);
      }
    } catch (e) {
      if (mine === turn.current) setError((e as Error).message);
    }
  }, deps);
  useEffect(() => {
    reload();
  }, [reload]);
  return { data, error, reload, setData };
}

/** Asks for a draft, reporting any failure. Unmounting stops the request, and nothing more comes of it. */
export function useAskDraft() {
  const { attempt } = useStore();
  const [busy, setBusy] = useState(false);
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);
  const ask = (body: Parameters<typeof draft>[0], onDone: (yaml: string) => void) => {
    const { signal } = (request.current = new AbortController());
    setBusy(true);
    return attempt(async () => {
      const yaml = await draft(body, signal);
      if (yaml !== null) onDone(yaml);
    }).finally(() => setBusy(false));
  };
  return { busy, ask };
}

/** State kept in the browser, so half-written feedback survives a reload. */
export function useDraft(key: string): [string, (v: string) => void] {
  const [value, setValue] = useState(() => localStorage.getItem(key) ?? "");
  useEffect(() => setValue(localStorage.getItem(key) ?? ""), [key]);
  return [
    value,
    (v) => {
      setValue(v);
      if (v) localStorage.setItem(key, v);
      else localStorage.removeItem(key);
    },
  ];
}

/** Rerenders every second while active, for running clocks. */
export function useClock(active: boolean) {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    if (!active) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [active]);
  return active ? now : Date.now();
}

export function useTitle(title: string) {
  const { runs } = useStore();
  const turn = runs?.filter((r) => r.status === "waiting").length ?? 0;
  useEffect(() => {
    document.title = `${turn ? `(${turn}) ` : ""}${title} · Workstream`;
  }, [title, turn]);
}
