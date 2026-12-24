import type { ChangeSet, KapiRuntime } from "@neokapi/kapi-playground/runtime";

// A finding's fix is the change operation the engine gave it. It goes back to
// the engine as it is, so the file is written the way kapi writes any file.

/** The part of the engine that reads and writes a file. */
export type Editor = Pick<KapiRuntime, "apply" | "read">;

type ChangeOp = ChangeSet["ops"][number];

const SCHEMA = "kapi.change/v1";

/** The most blocks a page of a read holds. The engine reads the file for each page. */
const PAGE = 1000;

/** The document's blocks in order: the key of each, and the revision of its text. */
async function readBlocks(rt: Editor, doc: string): Promise<{ key: string; rev: string }[]> {
  const blocks: { key: string; rev: string }[] = [];
  let cursor: string | undefined;
  do {
    const page = await rt.read({ doc, cursor, limit: PAGE });
    for (const b of page.blocks) blocks.push({ key: b.ref.block ?? "", rev: b.rev });
    cursor = page.next;
  } while (cursor);
  return blocks;
}

/**
 * The fixes the file `doc` can take, found by making them all in it: the caller
 * gives it a copy. The engine names each fix it refuses, and says what every
 * other one makes of its block. A block that reads back as anything else was not
 * written as it should be, so its fixes are left out.
 */
export async function possibleFixes(
  rt: Editor,
  doc: string,
  fixes: readonly string[],
): Promise<Set<string>> {
  let left = [...new Set(fixes)];
  if (left.length === 0) return new Set();
  const before = await readBlocks(rt, doc);
  while (left.length > 0) {
    const ops = left.map((fix) => JSON.parse(fix) as ChangeOp);
    const made = await rt.apply({ schema: SCHEMA, ops });
    if (made.status !== "applied") {
      const refused = new Set(made.ops.filter((o) => o.status === "refused").map((o) => o.i));
      if (refused.size === 0) return new Set();
      left = left.filter((_, i) => !refused.has(i));
      continue;
    }
    const block = new Map(made.ops.map((o) => [o.i, o.at?.block ?? ""]));
    // Of two fixes in one block, the later result holds both.
    const meant = new Map(before.map((b) => [b.key, b.rev]));
    for (const o of made.ops) if (o.after) meant.set(o.at?.block ?? "", o.after);
    // A block's key can come from its own words, so blocks go by their place.
    const after = await readBlocks(rt, doc);
    if (after.length !== before.length) return new Set();
    const wrong = new Set(
      before.filter((b, i) => after[i].rev !== meant.get(b.key)).map((b) => b.key),
    );
    // A block no fix names has to stay as it was, whatever the fixes are.
    const named = new Set(block.values());
    if ([...wrong].some((key) => !named.has(key))) return new Set();
    return new Set(left.filter((_, i) => !wrong.has(block.get(i) ?? "")));
  }
  return new Set();
}

/** Write one fix into the file it names. */
export async function applyFix(rt: Editor, fix: string): Promise<void> {
  const result = await rt.apply({ schema: SCHEMA, ops: [JSON.parse(fix) as ChangeOp] });
  if (result.status !== "applied") {
    throw new Error(result.ops[0]?.error?.message ?? result.error?.message ?? "");
  }
}

/** The words a fix puts in the text, which may take a capital the rule has not. */
export function fixText(fix: string): string {
  const op = JSON.parse(fix) as ChangeOp;
  return op.op === "replace_text" ? op.edits[0].text : "";
}
