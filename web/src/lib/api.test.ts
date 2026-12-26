import { afterEach, describe, expect, it, vi } from "vitest";
import { draft } from "./api";

afterEach(() => vi.unstubAllGlobals());

const reply = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

describe("draft", () => {
  it("passes on the reply and any failure", async () => {
    vi.stubGlobal("fetch", async () => reply(200, { yaml: "name: X\n" }));
    expect(await draft({ request: "x" }, new AbortController().signal)).toBe("name: X\n");
    vi.stubGlobal("fetch", async () => reply(400, { error: "No such harness" }));
    await expect(draft({ request: "x" }, new AbortController().signal)).rejects.toThrow("No such harness");
  });

  it("stops the request when aborted, without an error", async () => {
    const c = new AbortController();
    vi.stubGlobal("fetch", (_: string, init: RequestInit) => new Promise((_, reject) => init.signal!.addEventListener("abort", () => reject(init.signal!.reason))));
    const result = draft({ request: "x" }, c.signal);
    c.abort();
    expect(await result).toBeNull();
  });

  it.each([
    ["reply", 200, { yaml: "name: Late\n" }],
    ["failure", 400, { error: "Late" }],
  ])("ignores a late %s", async (_, status, body) => {
    const c = new AbortController();
    let send = (_: Response) => {};
    vi.stubGlobal("fetch", () => new Promise((r) => (send = r)));
    const result = draft({ request: "x" }, c.signal);
    c.abort();
    send(reply(status, body));
    expect(await result).toBeNull();
  });
});
