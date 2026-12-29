import type { DeckCard, ReviewContext } from "@neokapi/bowrain-client";
import { withTestProviders } from "./testProviders";
import { fireEvent, render, screen, within } from "@testing-library/react-native";

import { ContextSheetBody } from "../components/ContextSheet";
import { ReviewCard } from "../components/ReviewCard";
import { fileName, placeName, whereParts } from "../lib/where";

const card: DeckCard = {
  key: "b1:nb",
  blockId: "b1",
  item: "apps/kapi-desktop/build/config.yml",
  locale: "nb",
  collectionId: "c1",
  place: { key: "info.comments" },
  source: [{ text: "Kapi, the content workbench" }],
  target: [{ text: "Kapi, innholdsarbeidsbenken" }],
  targetRevision: "r:1",
  group: "closer",
  reason: "no pre-review score",
  reasonCode: "no_pre_review",
  notes: [],
  findingsCount: 0,
  failingFindingsCount: 0,
  ownWork: false,
};

describe("whereParts", () => {
  it("reads product and surface from a product/channel binding", () => {
    expect(whereParts({ name: "neokapi-desktop-build", channel: "neokapi/desktop" })).toEqual([
      "Neokapi",
      "Desktop",
    ]);
  });
  it("prefers the declared coordinates", () => {
    expect(
      whereParts({ name: "x", channel: "neokapi/desktop", coordinates: { product: "kapi" } }),
    ).toEqual(["Kapi", "Desktop"]);
  });
  it("falls back to the collection name, and to nothing", () => {
    expect(whereParts({ name: "site-docs" })).toEqual(["Site docs"]);
    expect(whereParts(undefined)).toEqual([]);
  });
  it("names a file by its last segment", () => {
    expect(fileName("apps/kapi-desktop/build/config.yml")).toBe("config.yml");
  });
});

describe("placeName", () => {
  it("names a cell by its sheet, and a text by its heading or its key", () => {
    expect(placeName({ title: "Prices", cell: "B4" })).toEqual({ text: "Prices, B4", key: false });
    expect(placeName({ cell: "B4" })).toEqual({ text: "B4", key: false });
    expect(placeName({ title: "Opening hours" })).toEqual({ text: "Opening hours", key: false });
    expect(placeName({ title: "Errors", key: "errors.timeout" })).toEqual({
      text: "errors.timeout",
      key: true,
    });
  });
  it("says nothing of a text the server says nothing about", () => {
    expect(placeName({})).toBeNull();
    expect(placeName(undefined)).toBeNull();
  });
});

describe("ReviewCard", () => {
  it("says which cell of a workbook a text is in, and never its internal name", async () => {
    await render(
      withTestProviders(
        <ReviewCard
          card={{
            ...card,
            blockId: "xl/sharedStrings.xml/si[0]",
            item: "rota.xlsx",
            place: { title: "Prices", cell: "B4" },
          }}
          sourceLanguage="en"
        />,
      ),
    );
    expect(screen.getByTestId("review-card-place")).toHaveTextContent("Prices, B4");
    expect(screen.queryByText(/sharedStrings|si\[0\]/)).toBeNull();
  });

  it("shows where the text ships, why it needs a look, and opens the details", async () => {
    const onDetails = jest.fn();
    await render(
      withTestProviders(
        <ReviewCard
          card={card}
          sourceLanguage="en"
          where={["Neokapi", "Desktop"]}
          onDetails={onDetails}
        />,
      ),
    );
    expect(screen.getByTestId("card-where")).toHaveTextContent("Neokapi · Desktop");
    expect(screen.getByTestId("card-why")).toHaveTextContent(/No pre-review yet/);
    expect(screen.getByText("config.yml")).toBeTruthy();
    expect(screen.queryByText(/No context for this text/)).toBeNull();
    await fireEvent.press(screen.getByTestId("card-details"));
    expect(onDetails).toHaveBeenCalled();
  });

  it("says how many other places the decision covers", async () => {
    const copy = {
      blockId: "b9",
      item: "apps/kapi-desktop/build/windows/info.json",
      name: "fixed.comments",
      collectionId: "c1",
      targetRevision: "r:9",
    };
    await render(
      withTestProviders(
        <ReviewCard
          card={{ ...card, copies: [copy, { ...copy, blockId: "b8" }] }}
          sourceLanguage="en"
        />,
      ),
    );
    expect(screen.getByTestId("card-copies")).toHaveTextContent(/2 other places/);
  });

  it("shows a self-review as a chip on the translation's label line, without the name", async () => {
    await render(
      withTestProviders(
        <ReviewCard
          card={{ ...card, selfReview: { by: "Asgeir", at: "2026-12-20T10:00:00Z" } }}
          sourceLanguage="en"
        />,
      ),
    );
    const label = within(screen.getByTestId("card-target-label"));
    expect(label.getByTestId("card-target-locale")).toHaveTextContent("nb");
    expect(label.getByTestId("card-self-review")).toHaveTextContent("Self-reviewed");
    expect(within(screen.getByTestId("card-header")).queryByTestId("card-self-review")).toBeNull();
    expect(screen.queryByText(/Asgeir/)).toBeNull();
  });

  it("words no reason for a quick card", async () => {
    await render(
      withTestProviders(
        <ReviewCard card={{ ...card, group: "fast", reasonCode: "fast" }} sourceLanguage="en" />,
      ),
    );
    expect(screen.queryByTestId("card-why")).toBeNull();
  });
});

describe("ContextSheetBody", () => {
  it("shows the strings around the text and marks the same wording", async () => {
    const context = {
      point: {
        default: false,
        collection: "neokapi-desktop-build",
        voice: { name: "neokapi documentation" },
      },
      neighbourhood: {
        note: "The first line of the About window",
        window: 2,
        before: [{ key: "b0", source: [{ text: "Kapi, the content workbench" }] }],
        after: [{ key: "b2", source: [{ text: "© neokapi" }] }],
      },
      history: {},
      judgement: {},
      provenance: {},
    } as unknown as ReviewContext;
    await render(
      withTestProviders(
        <ContextSheetBody
          card={card}
          scope={{ workspace: "w", project: "p" }}
          where={["Neokapi", "Desktop"]}
          load={async () => context}
          onClose={() => {}}
        />,
      ),
    );
    expect(await screen.findByTestId("details-this")).toBeTruthy();
    expect(screen.getByTestId("details-before-0")).toHaveTextContent(/Same text/);
    expect(screen.getByTestId("details-after-0")).not.toHaveTextContent(/Same text/);
    expect(screen.getByText("Neokapi desktop build")).toBeTruthy();
    expect(screen.getByText("neokapi documentation")).toBeTruthy();
    expect(screen.getByText("info.comments")).toBeTruthy();
    expect(screen.getByText("The first line of the About window")).toBeTruthy();
    expect(screen.queryByTestId("details-copy")).toBeNull();
  });

  it("names who self-reviewed the translation", async () => {
    await render(
      withTestProviders(
        <ContextSheetBody
          card={{ ...card, selfReview: { by: "Asgeir", at: "2026-12-20T10:00:00Z" } }}
          scope={{ workspace: "w", project: "p" }}
          where={[]}
          load={async () => ({}) as unknown as ReviewContext}
          onClose={() => {}}
        />,
      ),
    );
    expect(screen.getByTestId("details-self-review")).toHaveTextContent(
      /Self-reviewed by\s*Asgeir/,
    );
  });

  it("lists the copies a decision covers", async () => {
    await render(
      withTestProviders(
        <ContextSheetBody
          card={{
            ...card,
            copies: [
              {
                blockId: "b9",
                item: "apps/kapi-desktop/build/windows/info.json",
                place: { key: "fixed.comments" },
                collectionId: "c1",
                targetRevision: "r:9",
              },
            ],
          }}
          scope={{ workspace: "w", project: "p" }}
          where={[]}
          load={async () => ({}) as unknown as ReviewContext}
          onClose={() => {}}
        />,
      ),
    );
    expect(screen.getByTestId("details-copy")).toHaveTextContent(/info\.json/);
    expect(screen.getByText("fixed.comments")).toBeTruthy();
  });
});
