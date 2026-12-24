// @vitest-environment jsdom
import type { ComponentType } from "react";
import { describe, expect, it } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import { composeStories } from "@storybook/react-vite";
import * as checksStories from "../stories/DocumentChecks.stories";
import * as documentsStories from "../stories/Documents.stories";
import * as overviewStories from "../stories/Overview.stories";
import * as readerStories from "../stories/Reader.stories";
import * as reviewStories from "../stories/Review.stories";
import * as rulesStories from "../stories/Rules.stories";

// Every story renders without throwing, and each read-only preview draws no
// control for an action its port does not implement.
describe.each([
  ["Documents", documentsStories],
  ["Overview", overviewStories],
  ["Reader", readerStories],
  ["Review", reviewStories],
  ["Rules", rulesStories],
])("%s stories", (_, stories) => {
  const composed: Record<string, ComponentType> = composeStories(stories);
  it.each(Object.entries(composed))("%s renders", async (name, Story) => {
    const { container } = render(<Story />);
    if (name === "ReadOnly") await screen.findAllByRole("heading");
    expect(container.textContent?.length ?? 0).toBeGreaterThan(0);
  });
});

// These read what they draw, so each has its headings once the read is back.
describe("Document checks stories", () => {
  it.each(Object.entries(composeStories(checksStories)))("%s renders", async (_name, Story) => {
    render(<Story />);
    expect(await screen.findByRole("heading", { name: "Rules here" })).toBeInTheDocument();
  });
});

describe("read-only stories", () => {
  it("draw no action", async () => {
    const { ReadOnly: MapReadOnly } = composeStories(overviewStories);
    const { ReadOnly: ReaderReadOnly } = composeStories(readerStories);
    const { ReadOnly: RulesReadOnly } = composeStories(rulesStories);
    render(<MapReadOnly />);
    render(<ReaderReadOnly />);
    render(<RulesReadOnly />);
    await screen.findByRole("heading", { name: "docs/billing.md" });
    await screen.findByRole("listbox", { name: "Suggestions to decide" });
    expect(screen.queryByRole("button", { name: "Run on everything" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Fix/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Keep/ })).toBeNull();
  });
});
