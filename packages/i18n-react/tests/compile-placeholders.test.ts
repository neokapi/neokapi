/**
 * A runtime dictionary ships only translations that still have their holes.
 *
 * The runtime falls back to source for a key it cannot find, so leaving a
 * target out costs a sentence its translation. Shipping one that lost its
 * placeholders costs the sentence its count, its name or its link — and says
 * nothing about having done so. The dogfood loop produced 1221 of these in one
 * night, every one of them a string a reader would have been handed with the
 * value missing.
 */
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { describe, expect, it, vi } from "vite-plus/test";
import type { Block, File, Run } from "@neokapi/kapi-format";
import { newFile, marshalFile, sourceEditions } from "@neokapi/kapi-format";

import { runCompile } from "../src/commands/compile.ts";
import { tempDir } from "./temp-dir";

// block builds a catalog block from its source runs and its translations by
// language, each filed as an edition under its key.
function block({
  source = [{ text: "Welcome" }],
  targets = {},
  ...overrides
}: Partial<Block> & { source?: Run[]; targets?: Record<string, Run[]> } = {}): Block {
  const editions = sourceEditions(source);
  for (const [key, runs] of Object.entries(targets)) editions[key] = { runs };
  return {
    id: "b",
    hash: "h",
    translatable: true,
    type: "jsx:element",
    editions,
    placeholders: [],
    properties: { file: "App.tsx", line: 3, component: "App", jsxPath: "h1", element: "h1" },
    ...overrides,
  };
}

function fileWith(blocks: Block[]): File {
  return newFile({
    generator: { id: "test", version: "1" },
    project: { id: "compile-test", sourceLocale: "en" },
    documents: [{ id: "App", documentType: "jsx", path: "App.tsx", blocks }],
  });
}

async function compile(blocks: Block[], locale = "nb"): Promise<Record<string, string>> {
  const dir = tempDir("compile");
  mkdirSync(join(dir, "i18n"), { recursive: true });
  writeFileSync(join(dir, "i18n", "App.kbf.json"), marshalFile(fileWith(blocks)));
  const out = join(dir, "out");
  const quiet = vi.spyOn(console, "log").mockImplementation(() => {});
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  try {
    await runCompile([join(dir, "i18n"), "--locale", locale, "--out", out]);
  } finally {
    quiet.mockRestore();
    warn.mockRestore();
  }
  return JSON.parse(readFileSync(join(out, `${locale}.json`), "utf8")) as Record<string, string>;
}

describe("compile — a target keeps its source's placeholders or it does not ship", () => {
  it("ships a translation that carries them", async () => {
    const dict = await compile([
      block({
        hash: "kept",
        source: [{ text: "Reset on " }, { ph: { id: "1", equiv: "date" } }],
        targets: { nb: [{ text: "Nullstilles " }, { ph: { id: "1", equiv: "date" } }] },
      }),
    ]);
    expect(dict.kept).toBe("Nullstilles {date}");
  });

  it("leaves out one that dropped a placeholder", async () => {
    const dict = await compile([
      block({
        hash: "dropped",
        source: [{ text: "Reset on " }, { ph: { id: "1", equiv: "date" } }],
        targets: { nb: [{ text: "Nullstilles på nytt" }] },
      }),
    ]);
    expect(dict).not.toHaveProperty("dropped");
  });

  it("leaves out one that dropped a paired code", async () => {
    // The markers are what tx() re-attaches the element to; without them the
    // sentence renders as text and the link goes nowhere.
    const dict = await compile([
      block({
        hash: "unpaired",
        source: [
          { pcOpen: { id: "0", type: "jsx:element" } },
          { text: "docs" },
          { pcClose: { id: "0", type: "jsx:element" } },
        ],
        targets: { nb: [{ text: "dokumentasjon" }] },
      }),
    ]);
    expect(dict).not.toHaveProperty("unpaired");
  });

  it("leaves out one that invented a placeholder the source never had", async () => {
    // An extra token is not a missing value, it is a literal brace shown to a
    // reader — a translator's typo arriving in production dressed as markup.
    const dict = await compile([
      block({
        hash: "invented",
        source: [{ text: "Welcome" }],
        targets: { nb: [{ text: "Velkommen " }, { ph: { id: "1", equiv: "name" } }] },
      }),
    ]);
    expect(dict).not.toHaveProperty("invented");
  });

  it("counts them, so a target reusing one token where the source had two does not ship", async () => {
    const dict = await compile([
      block({
        hash: "halved",
        source: [
          { ph: { id: "1", equiv: "from" } },
          { text: " to " },
          { ph: { id: "2", equiv: "to" } },
        ],
        targets: { nb: [{ ph: { id: "1", equiv: "from" } }, { text: " til " }] },
      }),
    ]);
    expect(dict).not.toHaveProperty("halved");
  });

  it("still ships everything sound in the same file", async () => {
    const dict = await compile([
      block({
        hash: "sound",
        source: [{ text: "Save" }],
        targets: { nb: [{ text: "Lagre" }] },
      }),
      block({
        hash: "unsound",
        source: [{ text: "Reset on " }, { ph: { id: "1", equiv: "date" } }],
        targets: { nb: [{ text: "Nullstilles" }] },
      }),
    ]);
    expect(dict).toEqual({ sound: "Lagre" });
  });

  // An ICU plural carries its count inside the picker rather than as a token,
  // so the token comparison sees nothing on either side and lets a flattened
  // target through. The nightly delivered exactly that: the `other` branch on
  // its own, with the picker gone, so a reader is handed a sentence that no
  // longer says how many.
  it("leaves out one that flattened an ICU plural", async () => {
    const dict = await compile([
      block({
        hash: "flattened",
        source: [
          {
            plural: {
              pivot: "judged.length",
              forms: {
                one: [{ text: "The one pair has been judged." }],
                other: [{ text: "Every pair has been judged." }],
              },
            },
          },
        ],
        targets: { nb: [{ text: "Alle par er vurdert." }] },
      }),
    ]);
    expect(dict).not.toHaveProperty("flattened");
  });

  // The half that must not move. How many categories a language needs is a
  // property of that language: English writes two where Japanese writes one.
  // A target writing fewer than its source is correct and still ships.
  it("ships a plural whose target writes fewer categories than the source", async () => {
    const dict = await compile([
      block({
        hash: "fewer",
        source: [
          {
            plural: {
              pivot: "count",
              forms: { one: [{ text: "1 file" }], other: [{ text: "# files" }] },
            },
          },
        ],
        targets: {
          nb: [{ plural: { pivot: "count", forms: { other: [{ text: "# filer" }] } } }],
        },
      }),
    ]);
    expect(dict.fewer).toBe("{count, plural, other {# filer}}");
  });

  // A one-word branch is spelled like an argument, `{Gjestevisning}`, and is
  // still a sub-message: the words a translator writes in a branch are theirs.
  it("ships a select whose target writes a one-word case", async () => {
    const dict = await compile([
      block({
        hash: "oneword",
        source: [
          {
            select: {
              pivot: "role",
              cases: { admin: [{ text: "Admin view" }], other: [{ text: "Guest view" }] },
            },
          },
        ],
        targets: {
          nb: [
            {
              select: {
                pivot: "role",
                cases: { admin: [{ text: "Adminvisning" }], other: [{ text: "Gjestevisning" }] },
              },
            },
          ],
        },
      }),
    ]);
    expect(dict.oneword).toBe("{role, select, admin {Adminvisning} other {Gjestevisning}}");
  });

  // Reading a branch as a sub-message still reads the arguments inside it.
  it("leaves out a select that dropped an argument beside a one-word case", async () => {
    const dict = await compile([
      block({
        hash: "onewordhole",
        source: [
          {
            select: {
              pivot: "role",
              cases: {
                admin: [{ text: "Admin " }, { ph: { id: "1", equiv: "name" } }],
                other: [{ text: "Guest view" }],
              },
            },
          },
        ],
        targets: {
          nb: [
            {
              select: {
                pivot: "role",
                cases: { admin: [{ text: "Admin" }], other: [{ text: "Gjestevisning" }] },
              },
            },
          ],
        },
      }),
    ]);
    expect(dict).not.toHaveProperty("onewordhole");
  });

  // A picker whose argument the target renamed resolves against nothing at
  // render time, so it is as lost as a dropped token.
  it("leaves out one that renamed the picker's argument", async () => {
    const dict = await compile([
      block({
        hash: "renamed",
        source: [
          {
            plural: {
              pivot: "count",
              forms: { one: [{ text: "1 file" }], other: [{ text: "# files" }] },
            },
          },
        ],
        targets: {
          nb: [{ plural: { pivot: "antall", forms: { other: [{ text: "# filer" }] } } }],
        },
      }),
    ]);
    expect(dict).not.toHaveProperty("renamed");
  });

  // A placeholder inside a branch is a hole like any other, and this one is
  // caught today. It stays caught.
  it("leaves out one that dropped a placeholder from inside a branch", async () => {
    const dict = await compile([
      block({
        hash: "branchhole",
        source: [
          {
            plural: {
              pivot: "count",
              forms: {
                one: [{ text: "1 file for " }, { ph: { id: "1", equiv: "name" } }],
                other: [{ text: "# files for " }, { ph: { id: "1", equiv: "name" } }],
              },
            },
          },
        ],
        targets: {
          nb: [{ plural: { pivot: "count", forms: { other: [{ text: "# filer" }] } } }],
        },
      }),
    ]);
    expect(dict).not.toHaveProperty("branchhole");
  });

  // A number, date or time argument is ICU syntax that opens no picker, so
  // there is no head to compare and counting stays the right question. A target
  // that used one token where the source used two has lost a value.
  it("counts tokens in an ICU message that opens no picker", async () => {
    const dict = await compile([
      block({
        hash: "numberarg",
        source: [
          { text: "Updated {n, number} for " },
          { ph: { id: "1", equiv: "name" } },
          { text: " and " },
          { ph: { id: "2", equiv: "name" } },
        ],
        targets: {
          nb: [{ text: "Oppdatert {n, number} for " }, { ph: { id: "1", equiv: "name" } }],
        },
      }),
    ]);
    expect(dict).not.toHaveProperty("numberarg");
  });

  // Make plural in the editor: a flat source whose target language needs the
  // categories the source's did not. The target opens a plural on the
  // argument the source has as a plain placeholder, and ships.
  it("ships a flat message made plural on its own placeholder", async () => {
    const count = { ph: { id: "1", equiv: "count", data: "{count}" } };
    const dict = await compile([
      block({
        hash: "made",
        source: [count, { text: " files" }],
        targets: {
          nb: [
            {
              plural: {
                pivot: "count",
                forms: { one: [{ text: "# fil" }], other: [count, { text: " filer" }] },
              },
            },
          ],
        },
      }),
    ]);
    expect(dict.made).toBe("{count, plural, one {# fil} other {{count} filer}}");
  });

  it("leaves out a made plural that dropped another placeholder", async () => {
    const dict = await compile([
      block({
        hash: "madeshort",
        source: [
          { ph: { id: "1", equiv: "count" } },
          { text: " files for " },
          { ph: { id: "2", equiv: "user" } },
        ],
        targets: {
          nb: [{ plural: { pivot: "count", forms: { other: [{ text: "# filer" }] } } }],
        },
      }),
    ]);
    expect(dict).not.toHaveProperty("madeshort");
  });

  it("leaves out a plural on an argument the source never had", async () => {
    const dict = await compile([
      block({
        hash: "madeunknown",
        source: [{ ph: { id: "1", equiv: "count" } }, { text: " files" }],
        targets: {
          nb: [
            {
              plural: {
                pivot: "total",
                forms: { other: [{ ph: { id: "1", equiv: "count" } }, { text: " filer" }] },
              },
            },
          ],
        },
      }),
    ]);
    expect(dict).not.toHaveProperty("madeunknown");
  });
});

// The vectors core/tools reads as well (placeholder_parity_vectors_test.go), so
// the check kapi runs and this compile agree on whether a translation ships.
// Each is a message written as text, as an ICU message file holds it.
interface ParityVector {
  name: string;
  source: string;
  target: string;
  sound: boolean;
}

const vectors = (
  JSON.parse(
    readFileSync(
      new URL("../../../core/tools/testdata/placeholder-parity.json", import.meta.url),
      "utf8",
    ),
  ) as { vectors: ParityVector[] }
).vectors;

describe("compile — the placeholder parity vectors shared with core/tools", () => {
  it.each(vectors)("$name", async (v) => {
    const dict = await compile([
      block({
        hash: "vector",
        source: [{ text: v.source }],
        targets: { nb: [{ text: v.target }] },
      }),
    ]);
    if (v.sound) expect(dict.vector).toBe(v.target);
    else expect(dict).not.toHaveProperty("vector");
  });
});

// A source plural's elements are owed in the categories the target's language
// has, and other, whichever forms the translation writes: the rule the change
// service's code guard applies.
describe("compile — a plural is held to the target language's categories", () => {
  const name = { ph: { id: "1", type: "jsx:var", data: "{name}", equiv: "name" } } as const;
  const source: Run[] = [
    {
      plural: {
        pivot: "count",
        forms: { one: [{ text: "One file for " }, name], other: [{ text: "# files" }] },
      },
    },
  ];
  const otherOnly = (word: string): Run[] => [
    { plural: { pivot: "count", forms: { other: [{ text: `# ${word}` }] } } },
  ];
  const held = (locale: string, target: Run[]) =>
    compile([block({ hash: "held", source, targets: { [locale]: target } })], locale);

  it("ships a Japanese plural that writes other alone", async () => {
    expect((await held("ja", otherOnly("個のファイル"))).held).toBe(
      "{count, plural, other {# 個のファイル}}",
    );
  });

  it("leaves out a Norwegian plural that omits one, which owes one's argument", async () => {
    expect(await held("nb", otherOnly("filer"))).not.toHaveProperty("held");
  });

  it("ships a Polish plural in its four categories", async () => {
    const pl: Run[] = [
      {
        plural: {
          pivot: "count",
          forms: {
            one: [{ text: "Jeden plik dla " }, name],
            few: [{ text: "# pliki" }],
            many: [{ text: "# plików" }],
            other: [{ text: "# pliku" }],
          },
        },
      },
    ];
    expect(await held("pl", pl)).toHaveProperty("held");
  });

  it("holds a locale CLDR does not describe to every form", async () => {
    expect(await held("qps", otherOnly("fíléś"))).not.toHaveProperty("held");
    const every: Run[] = [
      {
        plural: {
          pivot: "count",
          forms: { one: [{ text: "Óñé fíĺé fóŕ " }, name], other: [{ text: "# fíĺéś" }] },
        },
      },
    ];
    expect(await held("qps", every)).toHaveProperty("held");
  });
});
