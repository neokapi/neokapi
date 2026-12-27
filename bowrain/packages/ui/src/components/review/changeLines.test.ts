import { describe, it, expect } from "vite-plus/test";
import type {
  ChangeSetOp,
  ChangeSetOpPayload,
  LogReleasePayload,
  OpType,
} from "../../types/brand-graph";
import { changeLines, changeNames, changeSetLines, doneLines, releaseDigests } from "./changeLines";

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
      "Stop requiring “use” in place of “utilize”",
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
          {
            kind: "term",
            id: "c-1",
            locale: "en",
            text: "team members",
            after: "{}",
            stated: true,
          },
          { kind: "term", id: "c-2", locale: "en", text: "banword", after: "{}" },
          { kind: "term", id: "c-2", locale: "en", text: "banword", before: "{}", after: "{ }" },
          { kind: "do_not_translate", id: "cloud", after: "{}" },
        ],
        digest: "d1",
      }),
    ).toEqual(['"teammates", not "team members"', "“banword”", "“Cloud”"]);
  });

  it("leaves out only a term that the server says a pushed rule states", () => {
    const rule = (forms?: string[]) =>
      JSON.stringify([{ text: "utilise", status: "forbidden", forms }]);
    const lines = (term: Partial<LogReleasePayload["changes"][number]>) =>
      changeLines(
        op("log.release", {
          project_id: "p-1",
          ops: ["op-1"],
          changes: [
            { kind: "ledger", id: "0wr1", text: '"use", not "utilise"', after: "{}" },
            { kind: "term", id: "c-1", locale: "en", text: "utilise", ...term },
          ],
          digest: "d1",
        }),
        nameOf,
      ).slice(1);
    expect(lines({ after: rule(), stated: true })).toEqual([]);
    expect(lines({ after: rule() })).toEqual([{ text: "Avoid “utilise”", locale: "en" }]);
    expect(lines({ before: rule() })).toEqual([{ text: "Remove “utilise”", locale: "en" }]);
    expect(lines({ after: rule(["utilising"]) })).toEqual([
      { text: "Avoid “utilise”", locale: "en", detail: "Other forms: “utilising”" },
    ]);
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

  it("says what a term had beside its status until now", () => {
    const said = (note?: string) =>
      JSON.stringify([{ text: "Utilise", status: "forbidden", note }]);
    const detail = (before: string, after: string) =>
      changeLines(
        op("log.release", {
          project_id: "p-1",
          ops: ["op-1"],
          changes: [{ kind: "term", id: "c-1", locale: "en", text: "utilise", before, after }],
          digest: "d1",
        }),
        nameOf,
      );
    expect(detail(said("use: apply"), said("use: use"))).toEqual([
      {
        text: "Avoid “Utilise”",
        locale: "en",
        detail: "Written instead until now: “apply”. Write “use” instead",
      },
    ]);
    expect(detail(said("Not in headings"), said())[0].detail).toBe(
      "Note until now: Not in headings",
    );
  });

  it("says that a term has or changes something the line does not name", () => {
    const detail = (after: object, before?: object) => {
      const rule = (says: object) =>
        JSON.stringify([
          {
            where: { projects: ["p-1"] },
            text: "utilise",
            locale: "en",
            status: "forbidden",
            ...says,
          },
        ]);
      return changeLines(
        op("log.release", {
          project_id: "p-1",
          ops: ["op-1"],
          changes: [
            {
              kind: "term",
              id: "c-1",
              locale: "en",
              text: "utilise",
              before: before && rule(before),
              after: rule(after),
            },
          ],
          digest: "d1",
        }),
        nameOf,
      )[0].detail;
    };
    const has = "It also has details that aren’t shown here.";
    const changes = "It also changes details that aren’t shown here.";
    const validity = { valid_to: "2027-01-01T00:00:00Z" };
    expect(detail({})).toBeUndefined();
    expect(detail({ validity })).toBe(has);
    expect(detail({ text_scope: "code" })).toBe(has);
    expect(detail({ coordinates: { brand: "acme" }, validity })).toBe(
      `Applies only to brand acme. ${has}`,
    );
    expect(detail({ where: { widened: true } })).toBe(has);
    expect(detail({ where: { projects: ["p-1", "p-2"] } })).toBe(has);
    expect(detail({ validity }, { validity })).toBeUndefined();
    expect(detail({}, { validity })).toBe(changes);
    expect(detail({ advisory: true }, {})).toBe(changes);
    expect(detail({ where: { projects: ["p-1", "p-2"] } }, {})).toBe(changes);
    expect(detail({ validity }, { status: "approved" })).toBe(
      `Status until now: approved. ${changes}`,
    );
  });

  it("says the other forms of a term now and until now, where a change is about them", () => {
    const detail = (kind: string, after?: string[], before?: string[] | null) => {
      const rule = (forms?: string[]) =>
        JSON.stringify(
          kind === "term"
            ? [{ text: "utilise", locale: "en", status: "forbidden", forms }]
            : {
                keeps: [
                  { text: "Quay", locale: "en", forms },
                  { text: "Kai", locale: "nb" },
                ],
              },
        );
      return changeLines(
        op("log.release", {
          project_id: "p-1",
          ops: ["op-1"],
          changes: [
            {
              kind,
              id: "c-1",
              text: kind === "term" ? "utilise" : "",
              before: before === null ? undefined : rule(before),
              after: rule(after),
            },
          ],
          digest: "d1",
        }),
        nameOf,
      )[0].detail;
    };
    for (const [kind, of] of [
      ["term", ""],
      ["do_not_translate", " of “Quay”"],
    ]) {
      expect(detail(kind, ["a", "b"], null)).toBe(`Other forms${of}: “a”, “b”`);
      expect(detail(kind, undefined, null)).toBeUndefined();
      expect(detail(kind, ["a", "b"], ["a"])).toBe(`Other forms${of}: “a”, “b”. Until now: “a”`);
      expect(detail(kind, ["a"], undefined)).toBe(`Other forms${of}: “a”. Until now: none`);
      expect(detail(kind, undefined, ["a"])).toBe(`Other forms${of}: none. Until now: “a”`);
    }
    // Forms that stay are named with the word, and not again with a name that is kept.
    expect(detail("term", ["a"], ["a"])).toBe("Other forms: “a”");
    expect(detail("do_not_translate", ["a"], ["a"])).toBeUndefined();

    const update = (forms?: string[]) =>
      changeLines(
        op("term.update", {
          concept_id: "c-1",
          locale: "en",
          text: "utilise",
          term: { ...term("forbidden", "utilise"), forms },
        } as ChangeSetOpPayload),
        nameOf,
      );
    expect(update(["utilised"])).toEqual([
      { text: "Avoid “utilise”", locale: "en", detail: "Other forms: “utilised”" },
    ]);
    expect(update()[0].detail).toBe("Other forms: none");
  });

  it("says which content a rule applies to, where a push limits or moves it", () => {
    const acme = { coordinates: { brand: "acme" } };
    const docs = { coordinates: { channel: "docs", brand: "acme" }, profile: "harbour" };
    const detail = (kind: string, after: object, before?: object) => {
      const rule = (says: object) =>
        JSON.stringify(
          kind === "term"
            ? [{ text: "utilise", locale: "en", status: "forbidden", ...says }]
            : { keeps: [{ text: "Quay", locale: "en" }], ...says },
        );
      return changeLines(
        op("log.release", {
          project_id: "p-1",
          ops: ["op-1"],
          changes: [
            {
              kind,
              id: "c-1",
              text: kind === "term" ? "utilise" : "",
              before: before && rule(before),
              after: rule(after),
            },
          ],
          digest: "d1",
        }),
        nameOf,
      )[0].detail;
    };
    for (const kind of ["term", "do_not_translate"]) {
      expect(detail(kind, acme)).toBe("Applies only to brand acme");
      expect(detail(kind, acme, {})).toBe("Applies only to brand acme. Until now to all content");
      expect(detail(kind, {}, acme)).toBe(
        "Applies to all content now. Until now only to brand acme",
      );
      expect(detail(kind, docs, acme)).toBe(
        "Applies only to brand acme, channel docs, “harbour”. Until now only to brand acme",
      );
      expect(detail(kind, acme, acme)).toBeUndefined();
    }
  });

  it("names a term that a push also adds, once", () => {
    const terms = [
      { text: "Quay", locale: "en", status: "preferred" as const },
      { text: "Kai", locale: "nb", status: "approved" as const },
    ];
    const released = (status: string) =>
      op("log.release", {
        project_id: "p-1",
        ops: ["op-1"],
        changes: terms.map((term) => ({
          kind: "term",
          id: "c-9",
          locale: term.locale,
          text: term.text.toLowerCase(),
          after: JSON.stringify([{ ...term, status }]),
        })),
        digest: "d1",
      });
    const create = op("concept.create", { concept: { id: "c-9", terms } as never });
    const linesOf = (status: string) =>
      changeSetLines([create, released(status)], nameOf).map(({ lines }) =>
        lines.map((l) => l.text),
      );
    expect(linesOf("preferred")[0]).toEqual(["Add “Quay”", "Add “Kai”"]);
    expect(linesOf("preferred")[1]).toEqual(["Prefer “Quay”", "Prefer “Kai”"]);
    expect(linesOf("approved")[1]).toEqual([]);
    expect(changeLines(released("approved"), nameOf).map((l) => l.text)).toEqual([
      "Add “Quay”",
      "Add “Kai”",
    ]);
  });

  it("keeps what a pushed rule says beside a line that is there already", () => {
    const rule = (status: string) => JSON.stringify([{ text: "utilise", status }]);
    const status = { concept_id: "c-1", locale: "en", text: "utilise", to: "forbidden" as const };
    const ops = [
      op("term.status", { ...status, from: "preferred" }),
      op("log.release", {
        project_id: "p-1",
        ops: ["op-1"],
        changes: ["en", "nb"].map((locale) => ({
          kind: "term",
          id: "c-1",
          locale,
          text: "utilise",
          before: rule("preferred"),
          after: rule("forbidden"),
        })),
        digest: "d1",
      }),
    ];
    const line = { text: "Avoid “utilise”", detail: "Status until now: preferred" };
    expect(changeSetLines(ops, nameOf).map(({ lines }) => lines)).toEqual([
      [{ ...line, locale: "en" }],
      [{ ...line, locale: "nb" }],
    ]);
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
      { text: "Stop requiring “use” in place of “utilize”", detail: "Plain words." },
    ]);

    const ops = [op("relation.remove", { relation_id: "r-1", relation }), removed];
    expect(changeSetLines(ops, nameOf).map(({ lines }) => lines.length)).toEqual([1, 0]);
  });
});

describe("what a change did, in words", () => {
  const term = (status: string, text = "utilise") => ({ text, locale: "en", status });
  const relation = { id: "r-1", source_id: "c-1", target_id: "c-2", created_at: "" };
  const useInstead = { ...relation, relation_type: "REPLACED_BY" };
  const status = { concept_id: "c-1", locale: "en", text: "utilise", from: "forbidden" };

  it.each<[OpType, unknown, string[]]>([
    ["term.status", { ...status, to: "admitted" }, ["Changed “utilise” (English) to Admitted"]],
    ["term.status", { ...status, to: "forbidden" }, ["Changed “utilise” (English) to Forbidden"]],
    [
      "concept.create",
      { concept: { id: "c-9", terms: [term("preferred", "cart"), term("", "basket")] } },
      ["Added “cart” (English) as Preferred", "Added “basket” (English)"],
    ],
    [
      "term.add",
      { concept_id: "c-1", term: term("proposed", "employ") },
      ["Added “employ” (English) as Proposed"],
    ],
    [
      "term.update",
      { concept_id: "c-1", locale: "en", text: "utilise", term: term("approved", "utilize") },
      ["Changed “utilise” (English) to “utilize”"],
    ],
    [
      "term.update",
      { concept_id: "c-1", locale: "en", text: "utilise", term: term("forbidden") },
      ["Changed “utilise” (English) to Forbidden"],
    ],
    [
      "term.remove",
      { concept_id: "c-1", locale: "en", text: "utilise" },
      ["Removed “utilise” (English)"],
    ],
    [
      "concept.update",
      { concept_id: "cloud", do_not_translate: true, definition: "Ours." },
      ["Left “Cloud” untranslated in every language", "Changed the definition of “Cloud”"],
    ],
    ["concept.delete", { concept_id: "c-1" }, ["Removed “utilize”"]],
    ["relation.add", { relation: useInstead }, ["Added: Write “use”, not “utilize”"]],
    ["relation.remove", { relation: useInstead }, ["Removed: Write “use”, not “utilize”"]],
    ["relation.remove", { relation_id: "r-1" }, ["Removed a link between two terms"]],
  ])("%s %j", (kind, payload, want) => {
    const done = doneLines(op(kind, payload as ChangeSetOpPayload), nameOf, () => "English");
    expect(done.map((l) => l.text)).toEqual(want);
  });
});
