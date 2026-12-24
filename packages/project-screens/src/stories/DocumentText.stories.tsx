import type { Meta, StoryObj } from "@storybook/react-vite";
import type {
  ChangeResult,
  Passage,
  PassageAccess,
  PassageAddress,
  PassageOwner,
} from "@neokapi/contract-types";
import { DocumentView, type PassageRead } from "@neokapi/ui-primitives/passage";
import { useState } from "react";
import { useDocumentText, type DocumentTextPort, type TextRights } from "../DocumentText";
import { readKapiMart } from "./fixtures";

const DOC = "site/about.html";
const NB: Record<string, string> = {
  p1: "Hvem vi er",
  p2: "Forretningsplanen vår.",
  p3: "Vi driver Quickcast fra to kontorer og en låve.",
  p4: "Hver bedrift vi jobber med, begynte som en butikk i en gate.",
  p5: "Skriv til oss om Quickcast, så svarer et menneske.",
};

/** The page about KapiMart, with its Norwegian translation. */
const read =
  (owner?: PassageOwner, access?: PassageAccess): PassageRead =>
  async (request) => {
    const passage = (await readKapiMart({
      ...request,
      ref: { doc: DOC, block: request.ref.block ?? "p1" },
    })) as Passage;
    return {
      ...passage,
      ref: request.ref,
      document: { ...passage.document, owner },
      container: { ...passage.container, kind: "document", more_before: false, more_after: false },
      units: passage.units.map((unit) => ({
        ...unit,
        ...(request.ref.edition && {
          edition: {
            rev: "r:1a2b3c4d5e6f7081",
            runs: [{ text: NB[unit.ref.block] }],
            status: "translated",
            waiting: unit.ref.block !== "p4",
            stale: unit.ref.block === "p3",
            rejected: unit.ref.block === "p4",
            access,
          },
        }),
      })),
    };
  };

/** A host that takes a change in half a second and keeps nothing. */
const apply: DocumentTextPort["apply"] = async ({ ops }): Promise<ChangeResult> => {
  await new Promise((done) => setTimeout(done, 500));
  return {
    schema: "kapi.change-result/v1",
    status: "applied",
    record: "e-1",
    docs: [],
    ops: ops.map(({ op }, i) => ({ i, op, status: "applied", at: { doc: DOC } })),
  };
};

interface PageProps {
  rights: TextRights;
  owner?: PassageOwner;
  access?: PassageAccess;
  edition?: string;
  block?: string;
}

/** The page of a document whose reader has these rights to its texts. */
function Page({ rights, owner, access, edition, block = "p3" }: PageProps) {
  const [at, setAt] = useState<PassageAddress>({ doc: DOC, block, edition });
  const [reader] = useState(() => read(owner, access));
  const text = useDocumentText(
    {
      rights: () => rights,
      apply,
      suggest: async () => ({ status: "proposed" }),
      draft: async () => undefined,
      languages: 3,
    },
    at.block ?? "",
  );
  return (
    <DocumentView
      at={at}
      read={reader}
      onPlace={(to) => (text.unsaved ? text.hold() : setAt(to))}
      linkOf={() => "https://content.example.com"}
      renderPlace={text.renderPlace}
    />
  );
}

/**
 * The text at the place of a document. A member edits it there, suggests
 * another wording of the original, and approves or rejects a translation. Enter
 * opens the editor, the keys on the buttons take the acts, and Save and next
 * goes from one text to the next.
 */
const meta: Meta<typeof Page> = {
  title: "Project screens/Document text",
  component: Page,
  decorators: [
    (Story) => (
      <div className="mx-auto max-w-4xl p-6 max-sm:p-3">
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof Page>;

/** A translation, for a member who may edit and approve it. Its original has changed. */
export const ATranslation: Story = {
  args: { edition: "nb", rights: { edit: "write", decide: true, draft: true } },
};

/** A translation a reviewer rejected, which waits for a new draft. */
export const Rejected: Story = {
  args: { block: "p4", edition: "nb", rights: { edit: "write", decide: true, draft: true } },
};

/** A translation that is held back, for a member who may not change it. */
export const Restricted: Story = {
  args: { edition: "nb", access: { state: "restricted" }, rights: {} },
};

/** The original, for a member who may write it. */
export const TheOriginal: Story = { args: { rights: { edit: "write" } } };

/** The original, for a member who suggests a wording to somebody who may write it. */
export const ToSuggest: Story = { args: { rights: { edit: "suggest" } } };

/** The original of a document that is edited in a repository. */
export const EditedElsewhere: Story = {
  args: { rights: {}, owner: { kind: "repository", name: "acme/site" } },
};

/** The original of a document whose owner could not be read just now. */
export const OwnerUnread: Story = { args: { rights: {}, owner: { kind: "unread" } } };
