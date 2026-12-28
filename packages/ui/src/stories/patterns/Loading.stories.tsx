import type { ReactNode } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import {
  DetailShape,
  DocumentShape,
  FieldsShape,
  LinesShape,
  ListDetailShape,
  LoadingFrame,
  PageHeaderShape,
  RowsShape,
  SearchShape,
  TableShape,
} from "../../components/LoadingShapes";

/**
 * What a first load shows: grey shapes in the place of the content. The rule is
 * in `packages/ui/docs/page-patterns.md`, section Loading.
 */
const meta: Meta<typeof LoadingFrame> = {
  title: "Patterns/Loading",
  component: LoadingFrame,
  parameters: { layout: "fullscreen" },
  decorators: [
    (Story) => (
      <div className="min-h-screen bg-background p-6 text-foreground">
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof LoadingFrame>;

function Named({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="space-y-2">
      <p className="text-xs text-muted-foreground">{name}</p>
      {children}
    </div>
  );
}

/** Rows: on the page, in a card, and as the list of a list with a detail pane. */
export const Rows: Story = {
  render: () => (
    <div className="grid gap-8 lg:grid-cols-2">
      <Named name="plain">
        <RowsShape mark="icon" second />
      </Named>
      <Named name="card">
        <RowsShape look="card" mark="avatar" second trail />
      </Named>
      <Named name="cards">
        <RowsShape look="cards" rows={4} mark="icon" second trail />
      </Named>
      <Named name="list">
        <RowsShape look="list" mark="icon" trail />
      </Named>
    </div>
  ),
};

/** A table on the page, and one in a card. */
export const Tables: Story = {
  render: () => (
    <div className="space-y-8">
      <TableShape />
      <div className="rounded-xl border bg-card p-4">
        <TableShape padded rows={3} />
      </div>
    </div>
  ),
};

/** A list with its search, and the selected item beside it. */
export const ListWithDetail: Story = {
  render: () => (
    <div className="h-[520px] overflow-hidden rounded-lg border border-border">
      <ListDetailShape listWidth={320} above={<SearchShape />} />
    </div>
  ),
};

/** The selected item of a list alone. */
export const Detail: Story = { render: () => <DetailShape /> };

/** A document. */
export const Document: Story = { render: () => <DocumentShape className="max-w-3xl" /> };

/** Settings, and a few lines of text. */
export const Fields: Story = {
  render: () => (
    <div className="max-w-3xl space-y-8">
      <FieldsShape />
      <LinesShape />
    </div>
  ),
};

/** A page: one frame around the title and the content, which a screen reader reads as one. */
export const Page: Story = {
  render: () => (
    <LoadingFrame className="mx-auto max-w-5xl">
      <PageHeaderShape subtitle actions={2} />
      <TableShape />
    </LoadingFrame>
  ),
};
