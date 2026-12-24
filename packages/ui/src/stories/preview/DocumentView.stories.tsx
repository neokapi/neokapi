import type { Meta, StoryObj } from "@storybook/react-vite";
import type { PassageAddress } from "@neokapi/contract-types";
import { passageLink } from "@neokapi/kapi-format";
import { ArrowLeft } from "lucide-react";
import * as React from "react";
import { DocumentView, type DocumentViewProps } from "../../components/passage";
import { Button } from "../../components/ui/button";
import { longDocument, readerOf } from "./documents";
import { DOC } from "./passages";

const { read } = readerOf(longDocument, { wait: 250 });

const linkOf = (at: PassageAddress) =>
  passageLink({
    ...at,
    server: "https://content.example.com",
    workspace: "acme",
    project: "docs",
    stream: "main",
  });

/** A page whose address follows the reader, as a host's does. */
function Page(props: DocumentViewProps): React.ReactElement {
  const [at, setAt] = React.useState(props.at);
  return <DocumentView {...props} at={at} onPlace={setAt} />;
}

const meta = {
  title: "Preview/Document",
  component: DocumentView,
  parameters: {
    docs: {
      description: {
        component:
          "A document, opened at a place in it. It reads on as the reader scrolls. A click on another text, or an arrow key from the place, goes on to that one, and the place has the link that opens it.",
      },
    },
  },
  decorators: [
    (Story) => (
      <div className="mx-auto max-w-4xl p-6 max-sm:p-3">
        <Story />
      </div>
    ),
  ],
  args: {
    at: { doc: DOC, block: "p-12" },
    read,
    linkOf,
    onPlace: () => {},
    backButton: (
      <Button size="sm" variant="ghost">
        <ArrowLeft aria-hidden />
        Documents
      </Button>
    ),
  },
  render: (args) => <Page {...args} />,
} satisfies Meta<typeof DocumentView>;

export default meta;
type Story = StoryObj<typeof meta>;

/** The place is in the middle of the page, and the text around it is here to read. */
export const AtAPlace: Story = {};

/** A link that names words opens on them. */
export const AtItsWords: Story = {
  args: { at: { doc: DOC, block: "p-12", words: "the export" } },
};

/** With no place, the document opens at its start. */
export const FromTheStart: Story = { args: { at: { doc: DOC } } };

/** The place is a cell of a table. */
export const InATable: Story = { args: { at: { doc: DOC, block: "t-2-1" } } };

/** The text of an old link has gone. The document is still there to open. */
export const PlaceGone: Story = { args: { at: { doc: DOC, block: "p-99" } } };

export const PhoneWidthDocument: Story = {
  decorators: [
    (Story) => (
      <div className="mx-auto w-[390px] border-x border-border">
        <Story />
      </div>
    ),
  ],
};
