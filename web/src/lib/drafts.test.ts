import { describe, expect, it } from "vitest";
import { type Drafts, saved, saveThen, unsaved, without } from "./drafts";

const drafts: Drafts = {
  "plan.md": { from: "old", text: "new" },
  "open.md": { from: "same", text: "same" },
  "notes.md": { from: "", text: "note" },
};

describe("drafts", () => {
  it("counts only edits that change the file", () => {
    expect(unsaved(drafts)).toEqual(["plan.md", "notes.md"]);
  });

  it("drops one draft and keeps the rest", () => {
    expect(Object.keys(without(drafts, "plan.md"))).toEqual(["open.md", "notes.md"]);
  });

  it("keeps what was typed during a save", () => {
    expect(saved(drafts, "plan.md", "new")).not.toHaveProperty("plan.md");
    expect(saved(drafts, "plan.md", "ne")["plan.md"]).toEqual({ from: "ne", text: "new" });
  });

  it("saves every edit before sending the decision", async () => {
    const calls: string[] = [];
    await saveThen(drafts, async (path, text) => calls.push(`${path}=${text}`), async () => calls.push("send"));
    expect(calls).toEqual(["plan.md=new", "notes.md=note", "send"]);
  });

  it("does not send the decision when a save fails", async () => {
    const calls: string[] = [];
    const save = async (path: string) => {
      if (path === "notes.md") throw new Error("disk full");
      calls.push(path);
    };
    await expect(saveThen(drafts, save, async () => calls.push("send"))).rejects.toThrow("Nothing was sent, because notes.md could not be saved: disk full");
    expect(calls).toEqual(["plan.md"]);
  });

  it("sends straight away when nothing was edited", async () => {
    const calls: string[] = [];
    await saveThen({}, async (path) => calls.push(path), async () => calls.push("send"));
    expect(calls).toEqual(["send"]);
  });
});
