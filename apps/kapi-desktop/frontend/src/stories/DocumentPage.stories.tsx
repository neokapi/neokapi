import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { spyOn } from "storybook/test";
import type { PassageRequest } from "@neokapi/contract-types";
import { READER_CLEAN, READER_WITH_FIXES } from "@neokapi/project-screens/fixtures";
import { DocumentPage } from "../components/DocumentPage";
import { ErrorProvider } from "../components/ErrorBanner";
import { TypedTextProvider } from "../context/TypedTextContext";
import { api } from "../hooks/useApi";
import { documentOf, documentView } from "../lib/screenTargets";
import type { KapiProject, ReaderFile } from "../types/api";
import { memoryPassages, memoryRev, memoryUnit, type MemoryDocument } from "./memoryPassages";

const DOC = "docs/billing.md";
const PROJECT: KapiProject = {
  version: "v1",
  name: "Fernwell",
  defaults: { source_language: "en", target_languages: ["fr", "de"] },
};

const french = (text: string, waiting = false) => ({
  rev: memoryRev([{ text }]),
  runs: [{ text }],
  status: waiting ? "translated" : "reviewed",
  ...(waiting ? { waiting } : {}),
});

const BILLING: MemoryDocument = {
  doc: DOC,
  title: "Billing",
  format: "markdown",
  units: [
    memoryUnit(DOC, "p1", "heading", "Billing", { level: 1, edition: french("Facturation") }),
    memoryUnit(DOC, "p2", "paragraph", "Login to see your invoices.", {
      edition: french("Connectez-vous pour voir vos factures.", true),
    }),
    memoryUnit(DOC, "p3", "paragraph", "Your credits reset on the first day of each month.", {
      edition: french("Vos crédits sont remis à zéro le premier jour de chaque mois."),
    }),
  ],
};

/** The page over a document in memory: the bindings it reads answer from here. */
function answer(reader: ReaderFile, marked: boolean) {
  const read = memoryPassages([BILLING]);
  spyOn(api, "passage").mockImplementation(async (_tab, body) => {
    const passage = await read(JSON.parse(body) as PassageRequest);
    const marks = marked
      ? [
          {
            kind: "finding" as const,
            id: "login",
            ref: { doc: DOC, block: "p2" },
            title: "Sign in, not Login",
            fails: true,
            span: {
              kind: "range" as const,
              start: { run: 0, offset: 0 },
              end: { run: 0, offset: 5 },
            },
            suggestion: "Sign in",
            fix: READER_WITH_FIXES.blocks[1].findings[0].fix,
          },
        ]
      : [];
    return JSON.stringify({ passage: { ...passage, marks } });
  });
  spyOn(api, "describeFormat").mockResolvedValue(
    JSON.stringify({ doc: DOC, ops: { set_content: { fields: {} } } }),
  );
  spyOn(api, "applyChanges").mockResolvedValue(
    JSON.stringify({ schema: "kapi.change-result/v1", status: "applied", docs: [], ops: [] }),
  );
  spyOn(api, "readerFile").mockResolvedValue(reader);
  spyOn(api, "blockHistory").mockResolvedValue(null);
  spyOn(api, "getReviewUnit").mockResolvedValue(null);
}

function Routed({ view }: { view: string }) {
  const [at, setAt] = useState(view);
  const [client] = useState(() => new QueryClient());
  const target = documentOf(at);
  return (
    <QueryClientProvider client={client}>
      <ErrorProvider>
        <TypedTextProvider>
          <div className="h-screen overflow-auto">
            {target ? (
              <DocumentPage
                tabID="t1"
                project={PROJECT}
                at={target.at}
                back={target.back}
                onNavigate={setAt}
              />
            ) : (
              <p className="p-6 text-sm">{at}</p>
            )}
          </div>
        </TypedTextProvider>
      </ErrorProvider>
    </QueryClientProvider>
  );
}

const meta: Meta<typeof Routed> = {
  title: "Project/DocumentPage",
  component: Routed,
  parameters: { layout: "fullscreen" },
};
export default meta;

type Story = StoryObj<typeof Routed>;

/** The original, with a finding a click fixes. */
export const WithAFinding: Story = {
  beforeEach: () => answer(READER_WITH_FIXES, true),
  args: { view: documentView({ doc: DOC, block: "p2" }, "content:checks") },
};

/** The French of the page. One text waits for a person. */
export const ATranslation: Story = {
  beforeEach: () => answer(READER_CLEAN, false),
  args: { view: documentView({ doc: DOC, block: "p2", edition: "fr" }, "review:translations") },
};
