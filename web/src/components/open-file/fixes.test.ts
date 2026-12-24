import { describe, expect, it, vi } from "vite-plus/test";
import type { ChangeResult, ChangeSet, ReadPage } from "@neokapi/kapi-playground/runtime";
import { applyFix, fixText, possibleFixes } from "./fixes";

const fix = (block: string, text = "partner") =>
  JSON.stringify({
    op: "replace_text",
    at: { doc: "/tmp/open/a.md", block },
    if_match: "r:0123456789abcdef",
    edits: [{ find: "seller", text }],
  });

/** A document of blocks "a" to "c", and a change service over it. */
function service(
  opts: {
    /** Blocks the service refuses to change. */
    refuses?: string[];
    /** Refuse the change set as a whole. */
    whole?: boolean;
    /** What the file holds once it is written, where that is not what was meant. */
    spoils?: Record<string, string>;
    /** Blocks whose key follows their text. */
    renames?: Record<string, string>;
  } = {},
) {
  const { refuses = [], whole = false, spoils = {}, renames = {} } = opts;
  let blocks = ["a", "b", "c"].map((key) => ({ key, rev: `${key}0` }));
  const apply = vi.fn(async (set: ChangeSet): Promise<ChangeResult> => {
    const at = set.ops.map((op) => ("at" in op && op.at?.block) || "");
    const any = whole || at.some((key) => refuses.includes(key));
    const now = new Map(blocks.map((b) => [b.key, b.rev]));
    const ops = set.ops.map((op, i) => {
      if (any) {
        return refuses.includes(at[i])
          ? {
              i,
              op: op.op,
              status: "refused",
              error: { code: "unsupported", message: "no writer" },
            }
          : { i, op: op.op, status: "not_applied" };
      }
      now.set(at[i], `${now.get(at[i])}+`);
      return { i, op: op.op, status: "applied", at: { block: at[i] }, after: now.get(at[i]) };
    });
    if (!any) {
      blocks = blocks.map(({ key }) => ({
        key: renames[key] ?? key,
        rev: spoils[key] ?? now.get(key) ?? "",
      }));
    }
    return {
      schema: "kapi.change-result/v1",
      status: any ? "refused" : "applied",
      record: null,
      docs: [],
      ops: whole ? [] : ops,
      ...(whole && { error: { code: "invalid", message: "not a change set" } }),
    } as ChangeResult;
  });
  // Two blocks to a page.
  const read = vi.fn(async ({ cursor }: { cursor?: string }) => {
    const from = Number(cursor ?? 0);
    return {
      blocks: blocks.slice(from, from + 2).map(({ key, rev }) => ({ ref: { block: key }, rev })),
      ...(from + 2 < blocks.length && { next: String(from + 2) }),
    } as unknown as ReadPage;
  });
  return { apply, read };
}

const DOC = "/tmp/open/a.md";

describe("the fixes a file can take", () => {
  it("are all of them when each block reads back as meant", async () => {
    const rt = service();
    expect(await possibleFixes(rt, DOC, [fix("a"), fix("c"), fix("a")])).toEqual(
      new Set([fix("a"), fix("c")]),
    );
    expect(rt.apply).toHaveBeenCalledOnce();
  });

  it("include several in one block", async () => {
    const both = [fix("a"), fix("a", "Partner")];
    expect(await possibleFixes(service(), DOC, both)).toEqual(new Set(both));
  });

  it("include one that changes the key of its block", async () => {
    const rt = service({ renames: { a: "partner" } });
    expect(await possibleFixes(rt, DOC, [fix("a")])).toEqual(new Set([fix("a")]));
  });

  it("leave out the ones the engine refuses, and keep the ones those held up", async () => {
    const rt = service({ refuses: ["b"] });
    expect(await possibleFixes(rt, DOC, [fix("a"), fix("b"), fix("c")])).toEqual(
      new Set([fix("a"), fix("c")]),
    );
  });

  it("leave out the ones of a block that reads back as something else", async () => {
    const rt = service({ spoils: { a: "a, and more" } });
    expect(await possibleFixes(rt, DOC, [fix("a"), fix("b")])).toEqual(new Set([fix("b")]));
  });

  it("are none when a block no fix names has changed", async () => {
    const rt = service({ spoils: { c: "c, changed" } });
    expect(await possibleFixes(rt, DOC, [fix("a"), fix("b")])).toEqual(new Set());
  });

  it("are none for a file kapi only reads", async () => {
    const all = [fix("a"), fix("b"), fix("c")];
    expect(await possibleFixes(service({ refuses: ["a", "b", "c"] }), DOC, all)).toEqual(new Set());
    expect(await possibleFixes(service({ whole: true }), DOC, all)).toEqual(new Set());
  });

  it("need no engine when there are none", async () => {
    const rt = service();
    expect(await possibleFixes(rt, DOC, [])).toEqual(new Set());
    expect(rt.read).not.toHaveBeenCalled();
    expect(rt.apply).not.toHaveBeenCalled();
  });
});

describe("a fix", () => {
  it("is written as the engine gave it", async () => {
    const rt = service();
    await applyFix(rt, fix("a"));
    expect(rt.apply.mock.calls[0][0]).toEqual({
      schema: "kapi.change/v1",
      ops: [JSON.parse(fix("a"))],
    });
  });

  it("fails with the engine's reason", async () => {
    await expect(applyFix(service({ refuses: ["a"] }), fix("a"))).rejects.toThrow("no writer");
  });

  it("shows the words it writes", () => {
    expect(fixText(fix("a", "Partner"))).toBe("Partner");
  });
});
