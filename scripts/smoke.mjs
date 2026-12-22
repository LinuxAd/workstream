#!/usr/bin/env node
// Opens the main pages of the built app in headless Chrome. Fails if a page does
// not draw, or writes anything to the console, including after its data has
// loaded. Uses its own data, port and Chrome profile, and stops only what it started.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";

const pages = ["/", "/workflows", "/workflows/new", "/improve", "/compare", "/scoreboard", "/settings"];
const quiet = 3000; // how long a page is watched after its last request finishes
const limit = 30_000;

const root = join(import.meta.dirname, "..");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const tmp = mkdtempSync(join(tmpdir(), "workstream-smoke-"));
const children = [];

/** Starts a program and waits for a line that matches ready. Resolves to null if it exits first. */
function start(command, args, env, ready) {
  const child = spawn(command, args, { cwd: root, env: { ...process.env, ...env }, stdio: ["ignore", "ignore", "pipe"] });
  child.log = "";
  child.done = new Promise((r) => child.on("close", r).on("error", (e) => r((child.log += e.message))));
  children.push(child);
  const found = new Promise((resolve) =>
    child.stderr.on("data", (b) => {
      child.log += b;
      const m = child.log.match(ready);
      if (m) resolve(m);
    }),
  );
  return { child, ready: Promise.race([found, child.done.then(() => null), sleep(limit).then(() => null)]) };
}

async function stop() {
  for (const c of children) c.kill();
  await Promise.race([Promise.all(children.map((c) => c.done)), sleep(10_000)]);
  for (const c of children) c.kill("SIGKILL");
  rmSync(tmp, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 });
}

function findChrome() {
  const names = ["google-chrome", "google-chrome-stable", "chromium", "chromium-browser"];
  const paths = process.env.PATH.split(delimiter).flatMap((d) => names.map((n) => join(d, n)));
  const found = process.env.CHROME || [...paths, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"].find((p) => existsSync(p));
  if (!found) throw new Error("The smoke check needs Chrome. Install it, or set CHROME to its path.");
  return found;
}

async function startApp() {
  // The app exits if its port is taken, so try others until one stays up.
  for (let port = 4450; port < 4500; port++) {
    const app = start("./workstream", ["--port", port, "--no-open"], { WORKSTREAM_HOME: join(tmp, "home") }, /Workstream is running/);
    if (await app.ready) return `http://localhost:${port}`;
    if (!app.child.log.includes("is in use")) throw new Error(`The app did not start:\n${app.child.log}`);
  }
  throw new Error("Ports 4450 to 4499 are all in use.");
}

/** Connects to Chrome. Calls on(sessionId, method, params) for each event. */
async function connect(url, on) {
  const ws = new WebSocket(url);
  await new Promise((resolve, reject) => {
    ws.onopen = resolve;
    ws.onerror = () => reject(new Error("Could not connect to Chrome"));
  });
  const calls = new Map();
  let id = 0;
  ws.onmessage = (m) => {
    const d = JSON.parse(m.data);
    if (!d.id) return on(d.sessionId, d.method, d.params);
    const { resolve, reject } = calls.get(d.id);
    calls.delete(d.id);
    if (d.error) reject(new Error(d.error.message));
    else resolve(d.result);
  };
  ws.onclose = () => calls.forEach(({ reject }) => reject(new Error("Chrome stopped")));
  return (method, params = {}, sessionId) =>
    new Promise((resolve, reject) => {
      calls.set(++id, { resolve, reject });
      ws.send(JSON.stringify({ id, method, params, sessionId }));
    });
}

/** Resolves to what is wrong with a page. */
async function check(send, listeners, url) {
  const problems = [];
  const pending = new Set();
  let loaded = false;
  let last = Date.now();
  // A context of its own, so the pages' event streams do not use up one connection pool.
  const { browserContextId } = await send("Target.createBrowserContext");
  const { targetId } = await send("Target.createTarget", { url: "about:blank", browserContextId });
  const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
  listeners.set(sessionId, (method, p) => {
    if (method === "Runtime.exceptionThrown") problems.push(p.exceptionDetails.exception?.description ?? p.exceptionDetails.text);
    if (method === "Runtime.consoleAPICalled") problems.push(p.args.map((a) => a.value ?? a.description).join(" "));
    if (method === "Log.entryAdded") problems.push(`${p.entry.text} ${p.entry.url ?? ""}`);
    if (method === "Page.loadEventFired") loaded = true;
    if (method === "Network.requestWillBeSent" && p.type !== "EventSource") pending.add(p.requestId);
    if (method === "Network.loadingFinished" || method === "Network.loadingFailed") pending.delete(p.requestId);
    if (/^Network\.(requestWillBeSent|loading)|loadEventFired/.test(method)) last = Date.now();
  });
  for (const domain of ["Runtime", "Log", "Network", "Page"]) await send(`${domain}.enable`, {}, sessionId);
  const { errorText } = await send("Page.navigate", { url }, sessionId);
  if (errorText) return [`did not load: ${errorText}`];
  for (const end = Date.now() + limit; !loaded || pending.size || Date.now() - last < quiet; await sleep(100)) {
    if (Date.now() > end) return [...problems, "did not finish loading"];
  }
  const expression = `!!document.querySelector("nav.side") && !!document.querySelector("main")?.innerText.trim()`;
  const { result } = await send("Runtime.evaluate", { expression }, sessionId);
  if (result.value !== true) problems.push("did not draw");
  return problems;
}

async function main() {
  const chrome = findChrome();
  const base = await startApp();
  const browser = start(chrome, ["--headless", "--disable-gpu", "--no-first-run", `--user-data-dir=${join(tmp, "chrome")}`, "--remote-debugging-port=0", "about:blank"], {}, /DevTools listening on (ws:\S+)/);
  const m = await browser.ready;
  if (!m) throw new Error(`Chrome did not start:\n${browser.child.log}`);
  const listeners = new Map();
  const send = await connect(m[1], (session, method, params) => listeners.get(session)?.(method, params));
  const results = await Promise.all(pages.map((p) => check(send, listeners, base + p)));
  results.forEach((problems, i) => console.log(problems.length ? `FAIL  ${pages[i]}\n${problems.join("\n").replace(/^/gm, "      ")}` : `ok    ${pages[i]}`));
  return results.some((p) => p.length) ? 1 : 0;
}

for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => stop().then(() => process.exit(1)));
let code = 1;
try {
  code = await main();
} catch (e) {
  console.error(e.message);
}
await stop();
process.exit(code);
