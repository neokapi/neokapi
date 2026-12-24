// Going from one language of a document to another on the desktop: what is read
// for it, what is kept, and what stands beside the text meanwhile.

import { afterEach, beforeEach, expect, it, vi } from "vite-plus/test";
import { useState } from "react";
import { act, render, screen, waitFor } from "./testUtils";
import userEvent from "@testing-library/user-event";
import type { PassageRequest } from "@neokapi/contract-types";
import { READER_WITH_MANY } from "@neokapi/project-screens/fixtures";
import { DocumentPage } from "../components/DocumentPage";
import { ErrorProvider } from "../components/ErrorBanner";
import { TypedTextProvider } from "../context/TypedTextContext";
import { api } from "../hooks/useApi";
import { documentOf, documentView } from "../lib/screenTargets";
import { memoryPassages, memoryRev, memoryUnit } from "../stories/memoryPassages";
import type { KapiProject, ReaderFile, ReaderRules } from "../types/api";

const { heard } = vi.hoisted(() => ({ heard: new Map<string, Set<() => void>>() }));
vi.mock("../hooks/useWailsEvent", async () => {
  const { useEffect } = await import("react");
  const useWailsEvents = (names: readonly string[], callback: () => void) =>
    useEffect(() => {
      for (const n of names) heard.set(n, (heard.get(n) ?? new Set()).add(callback));
      return () => names.forEach((n) => heard.get(n)?.delete(callback));
    }, [names, callback]);
  return { useWailsEvents, useWailsEvent: () => {} };
});
const emit = (name: string) => act(async () => heard.get(name)?.forEach((f) => f()));

const DOC = "docs/billing.md";
const project: KapiProject = {
  version: "v1",
  name: "Fernwell",
  defaults: { source_language: "en", target_languages: ["fr", "de"] },
};
const TEXT: Record<string, string> = {
  fr: "Connectez-vous pour voir vos factures.",
  de: "Melden Sie sich an, um Ihre Rechnungen zu sehen.",
};
const read = Object.fromEntries(
  Object.entries(TEXT).map(([locale, text]) => [
    locale,
    memoryPassages([
      {
        doc: DOC,
        title: "Billing",
        format: "markdown",
        units: [
          memoryUnit(DOC, "p2", "paragraph", "Sign in to see your invoices.", {
            edition: { rev: memoryRev([{ text }]), runs: [{ text }], status: "translated" },
          }),
        ],
      },
    ]),
  ]),
);
const rulesOf = (language: string): ReaderRules => ({
  rules: [{ kind: "note", rule: `A rule for ${language}`, status: "established" }],
  rules_total: 1,
  attention: [],
});
const mark = (edition: string) => ({
  kind: "finding" as const,
  id: `f-${edition}`,
  ref: { doc: DOC, block: "p2", edition },
  title: `Wrong in ${edition}`,
  fails: true,
  span: { kind: "range" as const, start: { run: 0, offset: 0 }, end: { run: 0, offset: 5 } },
});

/** The reads of marks, answered by the test. */
let marks: { edition: string; answer: () => Promise<void> }[];

beforeEach(() => {
  marks = [];
  vi.spyOn(api, "passage").mockImplementation(async (_tab, body) => {
    const request = JSON.parse(body) as PassageRequest;
    const edition = String(request.ref!.edition);
    const passage = await read[edition](request);
    if (request.marks?.length === 0) return JSON.stringify({ passage: { ...passage, marks: [] } });
    return new Promise<string>((resolve) =>
      marks.push({
        edition,
        answer: () =>
          act(async () =>
            resolve(JSON.stringify({ passage: { ...passage, marks: [mark(edition)] } })),
          ),
      }),
    );
  });
  vi.spyOn(api, "describeFormat").mockResolvedValue(null);
  vi.spyOn(api, "blockHistory").mockResolvedValue(null);
  vi.spyOn(api, "getReviewUnit").mockResolvedValue(null);
  vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_MANY);
  vi.spyOn(api, "readerRules").mockImplementation(async (_tab, _doc, language) =>
    rulesOf(language),
  );
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

let go: (view: string) => void;
function open(view: string) {
  function Routed() {
    const [at, setAt] = useState(view);
    go = (to) => act(() => setAt(to));
    const target = documentOf(at)!;
    return <DocumentPage tabID="t1" project={project} at={target.at} back="" onNavigate={setAt} />;
  }
  return render(
    <ErrorProvider>
      <TypedTextProvider>
        <Routed />
      </TypedTextProvider>
    </ErrorProvider>,
  );
}
const inLanguage = (edition: string) => documentView({ doc: DOC, edition });
const marked = () => document.querySelectorAll("[data-passage-mark]").length;
const beside = async () => {
  await userEvent.click(await screen.findByRole("button", { name: "About the text" }));
  return screen.findByRole("heading", { name: "Rules here" });
};

it("reads the rules of the other language, and checks nothing again", async () => {
  open(inLanguage("fr"));
  await beside();
  expect(await screen.findByText("A rule for fr")).toBeInTheDocument();
  go(inLanguage("de"));
  expect(screen.queryByText("A rule for fr")).toBeNull();
  expect(screen.getByRole("button", { name: /Sign in, not Login/ })).toBeInTheDocument();
  expect(await screen.findByText("A rule for de")).toBeInTheDocument();
  expect(api.readerFile).toHaveBeenCalledTimes(1);
});

it.each(["project-files-changed", "workspace:changed"])(
  "checks the original again after %s, and says what is found now",
  async (event) => {
    open(inLanguage("fr"));
    await beside();
    await screen.findByText("A rule for fr");
    vi.mocked(api.readerFile).mockResolvedValue({ ...READER_WITH_MANY, blocks: [], document: [] });
    vi.mocked(api.readerRules).mockResolvedValue(rulesOf("fr, changed"));
    await emit(event);
    expect(await screen.findByText("The checks found nothing.")).toBeInTheDocument();
    expect(await screen.findByText("A rule for fr, changed")).toBeInTheDocument();
    go(inLanguage("de"));
    expect(screen.getByText("The checks found nothing.")).toBeInTheDocument();
  },
);

it("shows old findings at once, and the ones of now when they are read", async () => {
  const start = Date.now();
  open(inLanguage("fr"));
  await beside();
  await screen.findByText("A rule for fr");
  let answer!: (file: ReaderFile) => void;
  vi.mocked(api.readerFile).mockReturnValue(new Promise((resolve) => (answer = resolve)));
  vi.spyOn(Date, "now").mockReturnValue(start + 60_000);
  go(inLanguage("de"));
  expect(await screen.findByText("A rule for de")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: /Sign in, not Login/ })).toBeInTheDocument();
  await waitFor(() => expect(api.readerFile).toHaveBeenCalledTimes(2));
  await act(async () => answer({ ...READER_WITH_MANY, blocks: [], document: [] }));
  expect(await screen.findByText("The checks found nothing.")).toBeInTheDocument();
});

it("never shows the marks of one language on the text of another", async () => {
  open(inLanguage("fr"));
  await screen.findByText(TEXT.fr);
  await waitFor(() => expect(marks).toHaveLength(1));
  go(inLanguage("de"));
  await screen.findByText(TEXT.de);
  // What was found in the French comes when the German is on screen.
  await marks[0].answer();
  expect(marked()).toBe(0);
  await waitFor(() => expect(marks).toHaveLength(2));
  expect(marks[1].edition).toBe("de");
  await marks[1].answer();
  await waitFor(() => expect(marked()).toBe(1));
  // And the marks on screen go with their text.
  go(inLanguage("fr"));
  expect(marked()).toBe(0);
  expect(await screen.findByText(/Connectez/)).toBeInTheDocument();
});
