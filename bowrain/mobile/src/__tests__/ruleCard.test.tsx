import type { ContextCard as Card, ContextRuleExamples } from "@neokapi/bowrain-client";
import { withTestProviders } from "./testProviders";
import { fireEvent, render, screen } from "@testing-library/react-native";

import { ContextCard } from "../components/ContextCard";
import { regexTokens } from "../lib/regexTokens";

const mockExamples = jest.fn<Promise<ContextRuleExamples>, unknown[]>();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      contextRuleExamples: (...a: unknown[]) => mockExamples(...a),
      with: () => client,
    };
    return { client };
  },
}));

const hype: Card = {
  item: { kind: "voice_rule", id: "ab12", profile: "docs" },
  kind: "voice_rule",
  revision: "r1",
  pattern: {
    list: "prohibited",
    regex: String.raw`\b(powerful|blazing)\b`,
    description: "Marketing superlatives",
    words: ["powerful", "blazing"],
  },
  where: { level: "project" },
  author: { kind: "person", agent_authored: false },
  own_work: false,
  actions: ["keep", "later"],
};

describe("regexTokens", () => {
  it("splits a regex into parts that join back to it", () => {
    const src = String.raw`(?i)\b(?:game[- ]changing|power\w+)s?{1,2}$`;
    const toks = regexTokens(src);
    expect(toks.map((t) => t.text).join("")).toBe(src);
    expect(toks.map((t) => t.kind)).toEqual([
      "group",
      "escape",
      "group",
      "literal",
      "set",
      "literal",
      "alternative",
      "literal",
      "escape",
      "repeat",
      "group",
      "literal",
      "repeat",
      "repeat",
      "anchor",
    ]);
  });
});

describe("voice rule card", () => {
  beforeEach(() => mockExamples.mockReset());

  it("leads with the description and the words, with the pattern behind a toggle", async () => {
    mockExamples.mockResolvedValue({
      examples: [{ before: "A ", match: "powerful", after: " engine.", item: "docs/intro.md" }],
      scanned: 3,
      complete: false,
    });
    await render(
      withTestProviders(<ContextCard card={hype} scope={{ ws: "hq", project: "p1" }} />),
    );
    expect(screen.getByTestId("context-pattern-description")).toHaveTextContent(
      "Marketing superlatives",
    );
    expect(screen.getByTestId("context-pattern-words")).toHaveTextContent("powerfulblazing");
    expect(screen.queryByTestId("context-pattern")).toBeNull();
    expect(await screen.findByTestId("rule-example")).toHaveTextContent(
      "A powerful engine.docs/intro.md",
    );
    expect(mockExamples).toHaveBeenCalledWith("hq", "p1", { profile: "docs", id: "ab12" });

    await fireEvent.press(screen.getByTestId("context-pattern-toggle"));
    expect(screen.getByTestId("context-pattern")).toHaveTextContent(
      String.raw`\b(powerful|blazing)\b`,
    );
  });

  it("says when nothing in the content matches", async () => {
    mockExamples.mockResolvedValue({ examples: [], scanned: 40, complete: true });
    await render(
      withTestProviders(<ContextCard card={hype} scope={{ ws: "hq", project: "p1" }} />),
    );
    expect(await screen.findByTestId("rule-examples-none")).toHaveTextContent(
      "Nothing in your content matches this rule.",
    );
  });

  it("shows the regex when the rule has neither a description nor a word list", async () => {
    const bare: Card = { ...hype, pattern: { list: "prohibited", regex: String.raw`\b\w+ly\b` } };
    await render(withTestProviders(<ContextCard card={bare} />));
    expect(screen.getByTestId("context-pattern")).toHaveTextContent(String.raw`\b\w+ly\b`);
    expect(screen.queryByTestId("context-pattern-toggle")).toBeNull();
    expect(mockExamples).not.toHaveBeenCalled();
  });

  it("lists what keeping a card approves", async () => {
    const waiting: Card = {
      ...hype,
      approval: {
        proposed_by: ["Maria Schmidt"],
        waiting: ["op1", "op2"],
        changes: [
          { kind: "term", id: "c1", locale: "en", text: "waitword", after: "{}" },
          { kind: "term", id: "c2", locale: "en", text: "oldword", before: "{}" },
          { kind: "do_not_translate", id: "c3", before: "{}", after: "{ }" },
        ],
        digest: "d1",
      },
    };
    await render(withTestProviders(<ContextCard card={waiting} />));
    const approval = screen.getByTestId("context-approval");
    expect(screen.getByTestId("context-proposed")).toHaveTextContent("Proposed by Maria Schmidt");
    expect(approval).toHaveTextContent(/Adds waitword · en/);
    expect(approval).toHaveTextContent(/Removes oldword · en/);
    expect(approval).toHaveTextContent(/Changes c3/);
  });

  it("shows no approval on a card that settles nothing waiting", async () => {
    await render(withTestProviders(<ContextCard card={hype} />));
    expect(screen.queryByTestId("context-approval")).toBeNull();
  });

  it("renders a card whose approval lists no changes", async () => {
    const empty = {
      ...hype,
      approval: { waiting: ["op1"], changes: null, digest: "d1" },
    } as unknown as Card;
    await render(withTestProviders(<ContextCard card={empty} />));
    expect(screen.queryByTestId("context-approval")).toBeNull();
  });
});
