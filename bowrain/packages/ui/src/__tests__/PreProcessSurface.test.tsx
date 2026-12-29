import { describe, it, expect, vi } from "vite-plus/test";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { PreProcessSurface } from "../components/PreProcessSurface";
import { StreamProvider } from "../context/StreamContext";
import { createMockAdapter } from "../stories/mock-adapter";
import { waitingBlock } from "../stories/reviewFixtures";
import type { ProjectInfo } from "../types/api";
import { renderPane } from "./reviewPane";

const project = { id: "p1", name: "Docs", target_languages: ["fr-FR"] } as ProjectInfo;

function open(result: { filled_blocks: number; kept_blocks: number }) {
  const adapter = createMockAdapter([waitingBlock({ id: "b1" })]);
  const stats = { total_blocks: 5, translated_blocks: 5, word_count: 9, ...result };
  adapter.pseudoTranslateFile = vi.fn(async () => stats);
  adapter.memoryTranslateFile = vi.fn(async () => stats);
  renderPane(
    adapter,
    <StreamProvider initialStream="spring">
      <PreProcessSurface project={project} fileName="docs/account.md" onBack={() => {}} />
    </StreamProvider>,
  );
  return adapter;
}

describe("filling a document", () => {
  it.each([
    ["pseudo", "pseudoTranslateFile"],
    ["memory", "memoryTranslateFile"],
  ] as const)("runs %s on the open document and stream", async (card, method) => {
    const adapter = open({ filled_blocks: 3, kept_blocks: 2 });
    await userEvent.click(screen.getByTestId(`preprocess-run-${card}`));
    const result = await within(screen.getByTestId(`preprocess-${card}`)).findByTestId(
      "preprocess-result",
    );
    expect(result).toHaveTextContent("Filled 3 blocks. 2 already had a translation.");
    expect(adapter[method]).toHaveBeenCalledWith(
      "demo",
      "p1",
      "docs/account.md",
      "fr-FR",
      "spring",
    );
  });

  it("says nothing about kept texts when there are none", async () => {
    open({ filled_blocks: 1, kept_blocks: 0 });
    await userEvent.click(screen.getByTestId("preprocess-run-memory"));
    expect((await screen.findByTestId("preprocess-result")).textContent?.trim()).toBe(
      "Filled 1 block.",
    );
  });

  it("points to Run now for AI, with no button of its own", () => {
    open({ filled_blocks: 0, kept_blocks: 0 });
    const card = screen.getByTestId("preprocess-ai");
    expect(card).toHaveTextContent("Select Run now on the project's Home.");
    expect(within(card).queryByRole("button")).toBeNull();
  });
});
