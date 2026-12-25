// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { EditionRuns } from "../explore/EditionRuns";
import { FocusPage } from "../explore/FocusPage";
import { makeExploreSource } from "../stories/explore-fixtures";
import type { ContextDataSource } from "../source";
import type { NeighboursAnswer, RelationSubject } from "../types";
import { linkTo } from "../stories/fixtures";

const scope = { project: "kapimart" };
const DECISION = { kind: "decision" as const, id: "web/en/faq.md|u-faq|fr" };

/** The fixture source, with the block page carrying text, limits and versions. */
function withBlockData(): ContextDataSource {
  const base = makeExploreSource({ venue: "local" });
  return {
    ...base,
    neighbours: async (node: RelationSubject, page) => {
      const answer = (await base.neighbours!(node, page)) as NeighboursAnswer;
      if (node.kind !== "block") return answer;
      return {
        ...answer,
        content: {
          source: { locale: "en", text: "Free returns within 30 days", status: "written" },
          targets: [
            { locale: "fr", text: "Retours gratuits", status: "established" },
            { locale: "de", text: "x".repeat(2000), status: "draft", truncated: true },
          ],
          cap: 2000,
        },
        limits: [
          { locale: "fr", limit: { max_chars: 20 }, chars: 16, lines: 1, words: 2 },
          { locale: "de", limit: { max_chars: 24 }, chars: 31, lines: 1, words: 3, over: true },
        ],
        shelves: [
          ...answer.shelves,
          {
            relation: "previous_versions",
            kind: "version",
            total: 1,
            items: [
              {
                ref: { kind: "version" as never, id: "m1/fr" },
                text: "Free returns",
                target: "Retours offerts",
                locale: "fr",
                at: "2026-11-01T10:00:00Z",
              },
            ],
          },
        ],
      };
    },
  };
}

describe("Block page data", () => {
  it("shows each edition's text, marks a cut one, and judges each limit", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={withBlockData()}
        node={{ kind: "block", id: "faq" }}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
      />,
    );
    const text = await screen.findByTestId("block-text");
    expect(within(text).getAllByTestId("edition")).toHaveLength(3);
    expect(within(text).getByTestId("edition-cut")).toHaveTextContent("2,000 characters");
    const limits = screen.getByTestId("block-limits");
    const rows = within(limits).getAllByRole("row");
    // Header, then the edition over its limit first.
    expect(rows[1]).toHaveAttribute("data-locale", "de");
    expect(within(limits).getByTestId("over-limit")).toHaveTextContent("Over the limit");
    expect(within(screen.getByTestId("versions")).getByText("Retours offerts")).toBeInTheDocument();
  });
});

/** The block page's text given as runs, in a YAML file whose value holds Markdown. */
function withRuns(): ContextDataSource {
  const base = makeExploreSource({ venue: "local" });
  return {
    ...base,
    neighbours: async (node: RelationSubject, page) => {
      const answer = (await base.neighbours!(node, page)) as NeighboursAnswer;
      if (node.kind !== "block") return answer;
      return {
        ...answer,
        subject: { ...answer.subject, document: "checks/comment-style.yaml" },
        content: {
          source: {
            locale: "en",
            text: "Hold to `style.comments`\nin the profile, for {count} files.",
            runs: [
              { text: "Hold to `style.comments`\nin the **profile**, for " },
              { ph: { id: "1", type: "var", data: "{count}", equiv: "{count}" } },
              { text: " files." },
            ],
          },
          targets: [{ locale: "fr", text: "Tenez-vous", runs: [{ text: "Tenez-vous" }] }],
          cap: 2000,
          markup: "markdown",
          unit: "overview",
        },
      };
    },
  };
}

describe("Block page runs", () => {
  it("draws Markdown as the document reads, keeps placeholders, and links to the block in the document", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={withRuns()}
        node={{ kind: "block", id: "faq" }}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
      />,
    );
    const text = await screen.findByTestId("block-text");
    const [source] = within(text).getAllByTestId("edition-markdown");
    expect(source.querySelector("code")).toHaveTextContent("style.comments");
    expect(source.querySelector("strong")).toHaveTextContent("profile");
    // The wrapped line is joined, and the placeholder reads as its name.
    expect(source).toHaveTextContent("style.comments in the profile, for count files.");
    expect(within(source).getByTestId("run-chip")).toHaveTextContent("count");
    expect(within(text).getByTestId("open-in-document")).toHaveAttribute(
      "href",
      "#doc=checks%2Fcomment-style.yaml&block=overview",
    );
  });
});

describe("Re-draft", () => {
  it("queues a re-draft from a stale approval and names the job", async () => {
    const onRedraft = vi.fn(async () => ({
      job_id: "job-7",
      status: "queued",
      document: "web/en/faq.md",
      unit: "u-faq",
      locale: "fr",
    }));
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource({ venue: "local" })}
        node={DECISION}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
        onRedraft={onRedraft}
      />,
    );
    const stale = await screen.findByTestId("stale-approval");
    await userEvent.click(within(stale).getByRole("button", { name: "Re-draft" }));
    expect(onRedraft).toHaveBeenCalledTimes(1);
    expect(await screen.findByTestId("redraft-queued")).toHaveTextContent("job-7");
    expect(within(stale).getByRole("button", { name: "Re-draft queued" })).toBeDisabled();
  });

  it("reads a character reference as its character, in plain text and in Markdown", () => {
    const runs = [
      { text: "Fast " },
      { ph: { id: "1", type: "code:entity", data: "&mdash;", equiv: "" } },
      { text: " and safe" },
    ];
    for (const markdown of [false, true]) {
      const { container, unmount } = render(<EditionRuns runs={runs} markdown={markdown} />);
      expect(container).toHaveTextContent("Fast \u2014 and safe");
      expect(screen.queryByTestId("run-chip")).toBeNull();
      unmount();
    }
  });
});
