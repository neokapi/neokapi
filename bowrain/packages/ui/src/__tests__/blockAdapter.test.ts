import { describe, it, expect } from "vite-plus/test";
import type { Run } from "@neokapi/kapi-format";
import { pluralEdit } from "@neokapi/editor";

import { translationOps } from "../api/contentChanges";
import { blockEdition, editedRuns } from "../components/blockAdapter";
import type { BlockInfo } from "../types/api";

const count: Run = { ph: { id: "0", type: "jsx:var", data: "{count}", equiv: "count" } };
const open: Run = { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "b" } };
const close: Run = { pcClose: { id: "1", type: "fmt:bold", data: "</b>", equiv: "b" } };
const runs = (list: Run[]) => list as NonNullable<BlockInfo["source_runs"]>;

function block(overrides: Partial<BlockInfo> = {}): BlockInfo {
  return {
    id: "b1",
    source: "You have {count} files",
    source_runs: runs([
      { text: "You have " },
      count,
      { text: " " },
      open,
      { text: "files" },
      close,
    ]),
    targets: {},
    translatable: true,
    properties: {},
    ...overrides,
  };
}

const pluralTarget = runs([
  {
    plural: {
      pivot: "count",
      forms: {
        one: [count, { text: " " }, open, { text: "fil" }, close],
        other: [count, { text: " " }, open, { text: "filer" }, close],
      },
    },
  },
]);

const translated = () =>
  block({
    targets: { nb: { text: "{count} filer", status: "translated" } },
    targets_runs: { nb: pluralTarget },
    target_revisions: { nb: "r7" },
  });

describe("blockEdition: a translation as the change service reads it", () => {
  it("reads a flat source as its reference, each code under its token", () => {
    const { content, reference } = blockEdition(block(), "nb");
    expect(reference.text).toBe('You have <x id="0/"/> <x id="1"/>files<x id="/1"/>');
    expect(reference.codes).toEqual({
      "0/": { kind: "placeholder", type: "jsx:var", equiv: "count" },
      "1": { kind: "paired", type: "fmt:bold", equiv: "b" },
    });
    expect(reference.structures).toEqual([]);
    expect(content).toMatchObject({ rev: "absent", text: "", structures: [] });
  });

  it("labels a character reference with its character, and an edit keeps the reference", () => {
    const amp: Run = { ph: { id: "1", type: "code:entity", data: "&amp;", equiv: "" } };
    const text = runs([{ text: "Terms " }, amp, { text: " conditions" }]);
    const b = block({
      source_runs: text,
      targets: { nb: { text: "Terms  conditions", status: "draft" } },
      targets_runs: { nb: text },
      target_revisions: { nb: "r1" },
    });
    const { content } = blockEdition(b, "nb");
    expect(content.codes?.["1/"].disp).toBe("&");
    const edit = { text: 'Vilkår <x id="1/"/> betingelser' };
    expect(editedRuns(b, "nb", [edit])).toEqual([
      { text: "Vilkår " },
      amp,
      { text: " betingelser" },
    ]);
  });

  it("lists a plural translation's branches with the path that reaches each", () => {
    const { content } = blockEdition(translated(), "nb");
    expect(content.rev).toBe("r7");
    expect(content.structures).toEqual([
      {
        path: [0],
        kind: "plural",
        pivot: "count",
        branches: {
          one: '<x id="0/"/> <x id="1"/>fil<x id="/1"/>',
          other: '<x id="0/"/> <x id="1"/>filer<x id="/1"/>',
        },
      },
    ]);
  });
});

describe("editedRuns and translationOps: a save from the target editor", () => {
  it("sends one branch by its path and keeps every code's data in the runs it shows", () => {
    const b = translated();
    const edits = [
      { path: [0, { plural: "one" as const }], text: '<x id="0/"/> <x id="1"/>fila<x id="/1"/>' },
    ];
    expect(translationOps("app.kbf", b, "nb", { runs: [], edits })).toEqual([
      {
        op: "set_content",
        at: { doc: "app.kbf", block: "b1", edition: "nb" },
        if_match: "r7",
        path: [0, { plural: "one" }],
        text: '<x id="0/"/> <x id="1"/>fila<x id="/1"/>',
      },
    ]);
    expect(editedRuns(b, "nb", edits)).toEqual([
      {
        plural: {
          pivot: "count",
          forms: {
            one: [count, { text: " " }, open, { text: "fila" }, close],
            other: [count, { text: " " }, open, { text: "filer" }, close],
          },
        },
      },
    ]);
  });

  it("reaches a plural inside a select case, and writes the edit into it", () => {
    const nested = runs([
      {
        select: {
          pivot: "role",
          cases: {
            admin: [
              {
                plural: {
                  pivot: "count",
                  forms: { one: [{ text: "Én fil" }], other: [count, { text: " filer" }] },
                },
              },
            ],
            other: [{ text: "Gjestevisning" }],
          },
        },
      },
    ]);
    const b = block({ targets_runs: { nb: nested }, target_revisions: { nb: "r3" } });
    const path = [0, { select: "admin" }, 0, { plural: "one" as const }];
    expect(blockEdition(b, "nb").content.structures?.map((s) => s.path)).toEqual([
      [0],
      [0, { select: "admin" }, 0],
    ]);
    expect(editedRuns(b, "nb", [{ path, text: "Ei fil" }])).toEqual([
      {
        select: {
          pivot: "role",
          cases: {
            admin: [
              {
                plural: {
                  pivot: "count",
                  forms: { one: [{ text: "Ei fil" }], other: [count, { text: " filer" }] },
                },
              },
            ],
            other: [{ text: "Gjestevisning" }],
          },
        },
      },
    ]);
  });

  it("sends a translation made plural as the whole edition, on the absent revision", () => {
    const b = block();
    const edit = pluralEdit(
      "count",
      { one: '<x id="0/"/> fil', other: '<x id="0/"/> filer' },
      {
        "0/": { kind: "placeholder", type: "jsx:var" },
      },
    );
    const [op] = translationOps("app.kbf", b, "nb", { runs: [], edits: [edit] });
    expect(op).toMatchObject({ op: "set_content", if_match: "absent" });
    expect(editedRuns(b, "nb", [edit])).toEqual([
      {
        plural: {
          pivot: "count",
          forms: { one: [count, { text: " fil" }], other: [count, { text: " filer" }] },
        },
      },
    ]);
  });

  it("sends runs built outside the editor as the whole edition", () => {
    const [op] = translationOps("app.kbf", translated(), "nb", { runs: [{ text: "Hei" }] });
    expect(op).toMatchObject({ if_match: "r7", runs: [{ text: "Hei" }] });
  });
});
