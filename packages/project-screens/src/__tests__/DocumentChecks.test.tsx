// @vitest-environment jsdom
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vite-plus/test";
import { DocumentChecks, type DocumentChecksProps } from "../DocumentChecks";
import type { ReaderFile } from "../types";
import {
  DECIDE_VIEW,
  MAP_PENDING,
  READER_CLEAN,
  READER_NOT_CHECKED,
  READER_WITH_FIXES,
  READER_WITH_MANY,
  readKapiMart,
} from "../stories/fixtures";

async function open(file: ReaderFile, props: Partial<DocumentChecksProps> = {}) {
  const readerFile = vi.fn(async () => file);
  const onPlace = vi.fn();
  render(
    <DocumentChecks
      port={{
        overviewSummary: async () => MAP_PENDING,
        readerFile,
        decideView: async () => DECIDE_VIEW,
        passage: readKapiMart,
      }}
      path="docs/billing.md"
      onPlace={onPlace}
      navigate={vi.fn()}
      {...props}
    />,
  );
  await screen.findByRole("heading", { name: "Rules here" });
  return { onPlace, readerFile };
}

const findings = () =>
  within(document.querySelector<HTMLElement>("[data-slot='document-findings']")!);

describe("what stands beside a document", () => {
  it("leads from a finding to its text, by the key an address names it with", async () => {
    const { onPlace } = await open(READER_WITH_MANY);
    await userEvent.click(findings().getByRole("button", { name: /Sign in, not Login/ }));
    expect(onPlace).toHaveBeenCalledWith("k-0");
    // One about the whole file leads nowhere.
    expect(findings().getByText("The file has no title.").closest("button")).toBeNull();
  });

  it("lists a finding in several texts once, and leads from each to the next", async () => {
    const { onPlace } = await open(READER_WITH_MANY);
    const repeated = findings().getByRole("button", { name: /use, not utilize/ });
    expect(repeated).toHaveTextContent("9 places");
    await userEvent.click(repeated);
    expect(onPlace).toHaveBeenLastCalledWith("k-0");
  });

  it("says which of its places the page is at", async () => {
    const { onPlace } = await open(READER_WITH_MANY, { place: "k-3" });
    const repeated = findings().getByRole("button", { name: /use, not utilize/ });
    expect(repeated).toHaveTextContent("4 of 9");
    await userEvent.click(repeated);
    expect(onPlace).toHaveBeenLastCalledWith("k-4");
  });

  it("goes on at the first place after the last, also from a block's id", async () => {
    const { onPlace } = await open(READER_WITH_MANY, { place: "u-8" });
    await userEvent.click(findings().getByRole("button", { name: /9 of 9/ }));
    expect(onPlace).toHaveBeenLastCalledWith("k-0");
  });

  it("lists the first findings, and the others on request", async () => {
    await open(READER_WITH_MANY);
    expect(findings().getAllByRole("listitem")).toHaveLength(6);
    await userEvent.click(findings().getByRole("button", { name: "Show 2 more" }));
    expect(findings().getAllByRole("listitem")).toHaveLength(8);
  });

  it("tells a document with nothing to report from one that nothing checks", async () => {
    await open(READER_CLEAN);
    expect(findings().getByText("The checks found nothing.")).toBeInTheDocument();
  });

  it("says that nothing is checked where no voice is set", async () => {
    await open(READER_NOT_CHECKED);
    expect(findings().getByText(/^Nothing is checked here/)).toBeInTheDocument();
    expect(findings().queryByText("The checks found nothing.")).toBeNull();
  });

  it("shows no rules of the language before, and keeps the findings of the original", async () => {
    const answers = new Map<string, (file: ReaderFile) => void>();
    const port = {
      overviewSummary: async () => MAP_PENDING,
      readerFile: (_: string, language = "") =>
        new Promise<ReaderFile>((resolve) => void answers.set(language, resolve)),
      decideView: async () => DECIDE_VIEW,
      passage: readKapiMart,
    };
    const rule = (text: string): ReaderFile => ({
      ...READER_WITH_MANY,
      rules: [{ kind: "note", rule: text, status: "established" }],
      rules_total: 1,
    });
    const at = (translation: string) => (
      <DocumentChecks
        port={port}
        path="docs/billing.md"
        translation={translation}
        onPlace={vi.fn()}
        navigate={vi.fn()}
      />
    );
    const { rerender } = render(at("fr"));
    await act(async () => answers.get("fr")!(rule("Say vous.")));
    expect(screen.getByText("Say vous.")).toBeInTheDocument();

    rerender(at("de"));
    expect(screen.queryByText("Say vous.")).toBeNull();
    expect(screen.getByRole("heading", { name: "Rules here" })).toBeInTheDocument();
    expect(findings().getByRole("button", { name: /Sign in, not Login/ })).toBeInTheDocument();
    await act(async () => answers.get("de")!(rule("Say Sie.")));
    expect(screen.getByText("Say Sie.")).toBeInTheDocument();
  });

  it("sends every fix together, and says what became of them", async () => {
    const send = vi.fn(async () => ({ status: "written" as const, outdated: 4 }));
    await open(READER_WITH_FIXES, { fixAll: { how: "write", send } });
    await userEvent.click(findings().getByRole("button", { name: "Fix all 2" }));
    expect(send).toHaveBeenCalledWith(READER_WITH_FIXES.blocks[1].findings.map((f) => f.fix));
    expect(await screen.findByText("Fixed. 4 translations need an update.")).toBeInTheDocument();
  });

  it("does not offer to suggest again what waits for approval", async () => {
    const send = vi.fn(async () => ({ status: "proposed" as const, left: 1 }));
    await open(READER_WITH_FIXES, { fixAll: { how: "propose", send } });
    await userEvent.click(findings().getByRole("button", { name: "Suggest all 2 changes" }));
    expect(
      await screen.findByText("Suggested, except for 1 text. It waits for approval."),
    ).toBeInTheDocument();
    await waitFor(() => expect(findings().queryByRole("button", { name: /Suggest/ })).toBeNull());
  });

  it("offers no action to a reader who may not change the document", async () => {
    await open(READER_WITH_FIXES);
    expect(screen.queryByRole("button", { name: /Fix|Suggest/ })).toBeNull();
    expect(findings().getAllByRole("listitem")).toHaveLength(3);
  });
});
