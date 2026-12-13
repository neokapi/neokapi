import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, within } from "storybook/test";
import type { CodeRead, StructureRead } from "@neokapi/contract-types";

import type { EditionContent, EditionEdit } from "../changes";
import { EditionEditor } from "../edit/EditionEditor";

// A translation in the editor, and how its structure follows the source: a
// plural message is translated in the target language's own plural forms, and
// a translation of a flat message may be made plural on one of its
// placeholders. Below each editor, the edits a save would send.

const codes: Record<string, CodeRead> = {
  "1/": { kind: "placeholder", type: "code:variable", equiv: "count" },
  "2": { kind: "paired", type: "fmt:bold" },
};

const pluralSource = {
  text: '<x id="1/"/> <x id="2"/>files<x id="/2"/>',
  codes,
  structures: [
    {
      path: [0],
      kind: "plural",
      pivot: "count",
      branches: { one: "One file", other: '<x id="1/"/> <x id="2"/>files<x id="/2"/>' },
    },
  ] satisfies StructureRead[],
};

const flatSource = { text: 'You have <x id="1/"/> files', codes };

function edition(locale: string, over: Partial<EditionContent> = {}): EditionContent {
  return {
    ref: { doc: "app.kbf", block: "b1", edition: locale },
    rev: "r1",
    text: "",
    codes,
    structures: [],
    ...over,
  };
}

function WithEdits(props: Omit<Parameters<typeof EditionEditor>[0], "onChange">) {
  const [edits, setEdits] = useState<EditionEdit[]>([]);
  return (
    <div className="max-w-xl space-y-3">
      <EditionEditor {...props} onChange={setEdits} />
      <pre className="text-[11px] text-muted-foreground" data-testid="edits">
        {JSON.stringify(edits, null, 1)}
      </pre>
    </div>
  );
}

const meta: Meta = {
  title: "Editor/Edit/EditionEditor",
  parameters: { layout: "padded" },
};

export default meta;
type Story = StoryObj;

/** The first Polish translation of a plural message: one, few, many and other. */
export const FirstTranslationPolish: Story = {
  render: () => (
    <WithEdits content={edition("pl", { rev: "absent" })} locale="pl" reference={pluralSource} />
  ),
  play: async ({ canvasElement }) => {
    const forms = canvasElement.querySelectorAll('[data-slot="edition-editor-plural-form"]');
    await expect([...forms].map((f) => f.getAttribute("data-form"))).toEqual([
      "one",
      "few",
      "many",
      "other",
    ]);
  },
};

/** Japanese has one plural form. */
export const FirstTranslationJapanese: Story = {
  render: () => (
    <WithEdits content={edition("ja", { rev: "absent" })} locale="ja" reference={pluralSource} />
  ),
};

/** A Norwegian translation of a flat message, made plural on `count` and flattened back. */
export const MakePlural: Story = {
  render: () => (
    <WithEdits
      content={edition("nb", { text: 'Du har <x id="1/"/> filer' })}
      locale="nb"
      reference={flatSource}
    />
  ),
  play: async ({ canvasElement }) => {
    const body = within(canvasElement);
    await userEvent.click(body.getByTestId("upgrade-to-plural"));
    await expect(await body.findByTestId("edits")).toHaveTextContent('"pivot": "count"');
    await userEvent.click(body.getByTestId("flatten-plural"));
    await expect(body.getByTestId("edits")).toHaveTextContent("[]");
  },
};

/** A plural translation the store holds: each form is edited on its own. */
export const PluralBranches: Story = {
  render: () => (
    <WithEdits
      content={edition("nb", {
        text: '<x id="1/"/> <x id="2"/>filer<x id="/2"/>',
        structures: [
          {
            path: [0],
            kind: "plural",
            pivot: "count",
            branches: { one: "Én fil", other: '<x id="1/"/> <x id="2"/>filer<x id="/2"/>' },
          },
        ],
      })}
      locale="nb"
      reference={pluralSource}
    />
  ),
};
