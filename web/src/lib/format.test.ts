import { describe, expect, it } from "vitest";
import type { Attempt } from "./api";
import { tokens } from "./format";

const attempt = (a: Partial<Attempt>): Attempt => ({ reason: "start", status: "succeeded", started_at: "", ...a });

describe("tokens", () => {
  it("totals the four counts and gives the breakdown", () => {
    const t = tokens(attempt({ harness: "pi", input_tokens: 6, output_tokens: 201, cache_read_tokens: 42694, cache_creation_tokens: 50820 }))!;
    expect(t.total).toBe("93.7K tokens");
    expect(t.help).toContain("Input 6 · output 201 · cache read 42,694 · cache creation 50,820.");
    expect(t.help).not.toContain("earlier attempts");
  });

  it("warns that Claude Code can count earlier attempts", () => {
    expect(tokens(attempt({ harness: "claude", output_tokens: 5 }))!.help).toContain("can include earlier attempts");
  });

  it("is undefined when none were recorded, as in old runs", () => {
    expect(tokens(attempt({}))).toBeUndefined();
  });
});
