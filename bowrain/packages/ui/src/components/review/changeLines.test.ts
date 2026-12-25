import { describe, it, expect } from "vite-plus/test";
import type { ChangeSetOp, ChangeSetOpPayload, OpType } from "../../types/brand-graph";
import { changeLines, changeNames, changeSetLines, releaseDigests } from "./changeLines";

const op = (kind: OpType, payload: ChangeSetOpPayload): ChangeSetOp => ({
  workspace_id: "ws-1",
  changeset_id: "cs-1",
  seq: 1,
  op: kind,
  payload,
  base_rev: 0,
  created_by: "u-1",
  created_at: "2026-06-13T10:00:00Z",
});
const names: Record<string, string> = { "c-1": "utilize", "c-2": "use", cloud: "Cloud" };
const nameOf = (id: string) => names[id] ?? id;
const text = (kind: OpType, payload: ChangeSetOpPayload) =>
  changeLines(op(kind, payload), nameOf).map((l) => l.text);

describe("what a change does, in words", () => {
  const term = (status: string, text = "utilize") => ({ text, locale: "en-US", status });
  const relation = {
    id: "r-1",
    source_id: "c-1",
    target_id: "c-2",
    relation_type: "REPLACED_BY" as const,
    created_at: "2026-06-13T10:00:00Z",
  };

  it.each<[OpType, unknown, string]>([
    [
      "term.status",
      { ...term("x"), concept_id: "c-1", from: "approved", to: "forbidden" },
      "Avoid “utilize”",
    ],
    [
      "term.status",
      { ...term("x"), concept_id: "c-1", from: "proposed", to: "preferred" },
      "Prefer “utilize”",
    ],
    [
      "term.status",
      { ...term("x"), concept_id: "c-1", from: "forbidden", to: "admitted" },
      "Allow “utilize”",
    ],
    ["term.add", { concept_id: "c-2", term: term("forbidden", "employ") }, "Avoid “employ”"],
    ["term.add", { concept_id: "c-2", term: term("approved", "employ") }, "Add “employ” for “use”"],
    ["term.remove", { concept_id: "c-1", locale: "de", text: "Warnung" }, "Remove “Warnung”"],
    [
      "term.update",
      { concept_id: "c-1", locale: "en-US", text: "utilise", term: term("approved") },
      "Write “utilize” for “utilise”",
    ],
    ["concept.delete", { concept_id: "c-1" }, "Remove “utilize”"],
    [
      "concept.update",
      { concept_id: "c-1", do_not_translate: true },
      "Leave “utilize” untranslated",
    ],
    [
      "concept.update",
      { concept_id: "c-1", do_not_translate: false },
      "Allow a translation of “utilize”",
    ],
    ["relation.add", { relation }, "Write “use”, not “utilize”"],
    ["relation.remove", { relation_id: "r-1" }, "Remove a link between two terms"],
    [
      "relation.remove",
      { relation_id: "r-1", relation },
      "Stop asking for “use” in place of “utilize”",
    ],
    [
      "relation.remove",
      { relation_id: "r-1", relation: { ...relation, relation_type: "RELATED" } },
      "Remove the link: “utilize” related to “use”",
    ],
  ])("%s %j", (kind, payload, said) => {
    expect(text(kind, payload as ChangeSetOpPayload)).toEqual([said]);
  });

  it("names a new concept by its first term, and gives each other term a line", () => {
    const create = op("concept.create", {
      concept: {
        id: "c-9",
        definition: "A charge that repeats.",
        terms: [term("preferred", "subscription"), term("forbidden", "membership")],
      },
    } as unknown as ChangeSetOpPayload);
    expect(changeLines(create, nameOf)).toEqual([
      { text: "Add “subscription”", locale: "en-US", detail: "A charge that repeats." },
      { text: "Avoid “membership”", locale: "en-US" },
    ]);
  });

  it("says what a changed link said before and says now, with the limits it holds in", () => {
    const now = {
      ...relation,
      relation_type: "RELATED" as const,
      validity: { tags: { market: "no" } },
    };
    expect(
      text("relation.add", { relation: now, replaces: relation } as ChangeSetOpPayload),
    ).toEqual(["Change Write “use”, not “utilize” to “utilize” related to “use” (market: no)"]);
  });

  it("names what it cannot find in words, and never by an id", () => {
    const change = {
      ops: [
        op("concept.create", {
          concept: { id: "c-9", terms: [term("approved", "subscription")] },
        } as unknown as ChangeSetOpPayload),
      ],
      concept_names: { "c-1": "utilize" },
    };
    const of = changeNames(change);
    expect(of("c-1")).toBe("utilize");
    expect(of("c-9")).toBe("subscription");
    expect(of("0wr1hex")).toBe("a term that is not in the list");
  });

  it("names each rule of a push once, and a recorded rule for the terms it names", () => {
    expect(
      text("log.release", {
        project_id: "p-1",
        ops: ["op-1"],
        changes: [
          { kind: "ledger", id: "0wr1", text: '"teammates", not "team members"', after: "{}" },
          { kind: "term", id: "c-1", locale: "en", text: "team members", after: "{}" },
          { kind: "term", id: "c-2", locale: "en", text: "banword", after: "{}" },
          { kind: "term", id: "c-2", locale: "en", text: "banword", before: "{}", after: "{ }" },
          { kind: "do_not_translate", id: "cloud", after: "{}" },
        ],
        digest: "d1",
      }),
    ).toEqual(['"teammates", not "team members"', "“banword”", "“Cloud”"]);
  });

  it("says that a pushed rule changes a status that a term has", () => {
    const rule = (status: string) => JSON.stringify([{ text: "utilise", status }]);
    const release = op("log.release", {
      project_id: "p-1",
      ops: ["op-1"],
      changes: [
        { kind: "ledger", id: "0wr1", text: '"use", not "utilise"', after: "{}" },
        {
          kind: "term",
          id: "c-1",
          locale: "en",
          text: "utilise",
          before: rule("preferred"),
          after: rule("forbidden"),
        },
      ],
      digest: "d1",
    });
    expect(changeLines(release, nameOf)).toEqual([
      { text: '"use", not "utilise"', locale: undefined },
      { text: "Avoid “utilise”", locale: "en", detail: "Status until now: preferred" },
    ]);
    expect(releaseDigests([release, op("concept.delete", { concept_id: "c-1" })])).toEqual(["d1"]);
  });

  it("says what a pushed replacement does, once", () => {
    const pushed = (rule: { before?: string; after?: string }) =>
      op("log.release", {
        project_id: "p-1",
        ops: ["op-1"],
        changes: [{ kind: "replaced_by", id: "r-1", ...rule }],
        digest: "d1",
      });
    const rule = JSON.stringify({ source: "c-1", target: "c-2", note: "Plain words." });
    expect(changeLines(pushed({ after: rule }), nameOf)).toEqual([
      { text: "Write “use”, not “utilize”", detail: "Plain words." },
    ]);
    const removed = pushed({ before: rule });
    expect(changeLines(removed, nameOf)).toEqual([
      { text: "Stop asking for “use” in place of “utilize”", detail: "Plain words." },
    ]);

    const ops = [op("relation.remove", { relation_id: "r-1", relation }), removed];
    expect(changeSetLines(ops, nameOf).map(({ lines }) => lines.length)).toEqual([1, 0]);
  });
});
