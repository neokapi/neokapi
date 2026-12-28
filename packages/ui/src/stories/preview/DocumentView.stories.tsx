import type { Meta, StoryObj } from "@storybook/react-vite";
import type { PassageAddress } from "@neokapi/contract-types";
import { passageLink } from "@neokapi/kapi-format";
import { ArrowLeft } from "lucide-react";
import * as React from "react";
import { DocumentView, type DocumentViewProps } from "../../components/passage";
import { Button } from "../../components/ui/button";
import { cn } from "../../lib/utils";
import { longDocument, readerOf, translatedDocument } from "./documents";
import { useFixableDocument, type FixableOptions } from "./fixes";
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

/** A page whose address and filter follow the reader, as a host's do. */
function Page(props: DocumentViewProps): React.ReactElement {
  const [{ at, only }, show] = React.useState({ at: props.at, only: props.only });
  return (
    <DocumentView
      {...props}
      at={at}
      only={only}
      onPlace={(at) => show((now) => ({ ...now, at }))}
      onOnly={(only, at) => show({ at, only })}
    />
  );
}

/** The page of a document whose reader may do something about its findings. */
function Fixable(props: DocumentViewProps & FixableOptions): React.ReactElement {
  const { how, wait = 250, refuse, outdated, ...view } = props;
  const { read, fixes } = useFixableDocument({ how, wait, refuse, outdated });
  return <Page {...view} read={read} fixes={fixes} />;
}

const RULES = ["Sign in, not Login", "use, not utilize", "Address the reader as you."];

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
    (Story, { args }) => (
      <div className={cn("mx-auto p-6 max-sm:p-3", args.panel ? "max-w-6xl" : "max-w-4xl")}>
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

/** The translations nobody has approved yet, to work through one by one. */
export const WaitingForApproval: Story = {
  args: {
    at: { doc: DOC, edition: "nb" },
    only: { standing: "waiting" },
    read: readerOf(translatedDocument, { wait: 250 }).read,
  },
};

/** The texts that say the words, in either language, with the words filled. */
export const FoundWords: Story = {
  args: { ...WaitingForApproval.args, only: { text: "first error" } },
};

const phone: Story["decorators"] = [
  (Story) => (
    <div className="mx-auto w-[390px] border-x border-border">
      <Story />
    </div>
  ),
];

/** Each fix stands beneath its text: the words that go, and those that come. */
export const WithFixes: Story = {
  args: { at: { doc: DOC, block: "b2" } },
  render: (args) => <Fixable {...args} how="write" outdated={3} />,
};

/** A reader who may not edit the text suggests the change to somebody who may. */
export const WithFixesToSuggest: Story = {
  args: { at: { doc: DOC, block: "b2" } },
  render: (args) => <Fixable {...args} how="propose" />,
};

/** The holder of the document turned the fix down, and says why. */
export const WithARefusedFix: Story = {
  args: { at: { doc: DOC, block: "b2" } },
  render: (args) => (
    <Fixable {...args} how="write" refuse="Somebody changed this block. You now see it as it is." />
  ),
};

/** Whoever may do neither sees what was found, and no button. */
export const WithoutPermissionToFix: Story = {
  args: { at: { doc: DOC, block: "b2" } },
  render: (args) => <Fixable {...args} />,
};

export const PhoneWidthFixes: Story = { ...WithFixes, decorators: phone };

/** What holds for the whole document stands beside it. A narrow page has it behind one button. */
export const WithAPanel: Story = {
  args: {
    panel: {
      label: "Rules",
      render: () => (
        <ul className="space-y-2 text-sm">
          {RULES.map((rule) => (
            <li key={rule}>{rule}</li>
          ))}
        </ul>
      ),
    },
  },
};

export const PhoneWidthDocument: Story = { decorators: phone };

export const PhoneWidthWaiting: Story = { ...WaitingForApproval, decorators: phone };
