import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { Button } from "@neokapi/ui-primitives";
import {
  DocumentsView,
  type DocumentItem,
  type DocumentsFilter,
  type DocumentsViewProps,
} from "../DocumentsView";

const LANGUAGES = [
  { locale: "nb", waiting: 41 },
  { locale: "de", waiting: 12 },
  { locale: "fr", waiting: 0 },
  { locale: "ja", waiting: 0 },
];

const document = (path: string, texts: number, over: Partial<DocumentItem> = {}): DocumentItem => ({
  name: path,
  texts,
  words: texts * 11,
  languages: {
    nb: { untranslated: 0, waiting: Math.round(texts / 3), rejected: 1 },
    de: { untranslated: Math.round(texts / 2), waiting: Math.round(texts / 8), rejected: 0 },
    fr: { untranslated: 0, waiting: 0, rejected: 0 },
    ja: { untranslated: texts, waiting: 0, rejected: 0 },
  },
  ...over,
});

const DOCUMENTS: DocumentItem[] = [
  document("content/app/checkout.json", 48, { collection: "App" }),
  document("content/app/search.json", 26, { collection: "App" }),
  document("content/emails/booking-confirmed.html", 18, { collection: "Emails" }),
  document("content/legal/terms.md", 92, { languages: undefined }),
];

/** A host of a story: it links nowhere and keeps the filter in state. */
function Host(over: Partial<DocumentsViewProps>) {
  const [filter, setFilter] = useState<DocumentsFilter>(over.filter ?? {});
  return (
    <DocumentsView
      documents={DOCUMENTS}
      total={DOCUMENTS.length}
      base="content/"
      languages={LANGUAGES}
      columns={LANGUAGES.map((l) => l.locale)}
      counts={{ all: 184, untranslated: 0, waiting: 41, rejected: 3, failing: 6 }}
      onShowAll={() => setFilter({})}
      link={(_, props) => <a href="#document" {...props} />}
      onUpload={() => {}}
      rowActions={() => (
        <Button variant="ghost" size="icon-sm" aria-label="Actions">
          …
        </Button>
      )}
      {...over}
      filter={filter}
      onFilter={setFilter}
    />
  );
}

const meta: Meta<typeof DocumentsView> = {
  title: "Project screens/Documents",
  component: DocumentsView,
  parameters: { layout: "fullscreen" },
  render: (args) => <Host {...args} />,
};
export default meta;
type Story = StoryObj<typeof DocumentsView>;

export const Default: Story = {};

/** With a language picked, the texts are counted by where they stand in it. */
export const InOneLanguage: Story = { args: { filter: { locale: "nb", standing: "waiting" } } };

export const OneDocument: Story = { args: { documents: DOCUMENTS.slice(0, 1), total: 1 } };

/** The first page of a long list. */
export const Many: Story = {
  args: {
    documents: Array.from({ length: 50 }, (_, i) =>
      document(`content/guide/chapter-${String(i + 1).padStart(3, "0")}.md`, 140),
    ),
    total: 252,
    base: "content/guide/",
    onMore: () => {},
  },
};

export const LongNames: Story = {
  args: {
    documents: [
      document(
        "content/customer-stories/2026/how-a-regional-ferry-operator-publishes-its-timetables-in-nine-languages.md",
        1240,
        { collection: "Marketing pages for the spring launch in every region" },
      ),
      ...DOCUMENTS,
    ],
    total: 5,
  },
};

export const NothingFound: Story = {
  args: { documents: [], total: 0, filter: { text: "invoice" } },
};

export const Empty: Story = { args: { documents: [], total: 0, base: "", counts: undefined } };

export const Reading: Story = { args: { documents: undefined } };

export const Failed: Story = { args: { documents: undefined, error: new Error("offline") } };
