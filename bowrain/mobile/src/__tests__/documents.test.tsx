// The Documents part of the Content tab: a project's files a page at a time,
// each named by its own name and folder, narrowed to a collection, and opened
// with nothing of a text in the address.
import type { DocumentList as Page } from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react-native";
import { router } from "expo-router";

import { DocumentList } from "../components/content/DocumentList";
import { documentName, documentsOf } from "../lib/documents";
import { startAt } from "./routerMock";
import { withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

const mockDocuments = jest.fn<Promise<Page>, [unknown, { collection?: string; offset?: number }]>();
jest.mock("../lib/auth", () => {
  const client = {
    documents: (s: unknown, o: { collection?: string; offset?: number }) => mockDocuments(s, o),
    with: () => client,
  };
  return { useAuth: () => ({ client }) };
});

const doc = (id: string, path: string, locales: string[] = []) => ({
  id,
  item: path,
  path,
  locales,
});
const collections = [
  { id: "c1", name: "Help Center", documents: 2 },
  { id: "", name: "", documents: 1 },
];
const page = (documents: Page["documents"], more: Partial<Page> = {}): Page => ({
  documents,
  total: 3,
  base: "docs/",
  collections,
  ...more,
});

const recent = { ws: "acme", project: "p1", name: "Website" };
const list = () => render(withTestProviders(<DocumentList recent={recent} />));

beforeEach(() => {
  jest.clearAllMocks();
  startAt();
  mockDocuments.mockResolvedValue(page([doc("a", "docs/billing.md", ["fr", "nb"])]));
});

describe("documentName", () => {
  it("gives a file's own name, and its folder below what every file shares", () => {
    expect(documentName("docs/help/billing.md", "docs/")).toEqual({
      name: "billing.md",
      folder: "help",
    });
    expect(documentName("docs/billing.md", "docs/")).toEqual({ name: "billing.md", folder: "" });
    expect(documentName("app.json", "")).toEqual({ name: "app.json", folder: "" });
  });
});

describe("the documents of a project", () => {
  it("open in the languages they are translated into", async () => {
    await list();
    expect(await screen.findByText("3 documents")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("document-a"));
    expect(router.push).toHaveBeenCalledWith({
      pathname: "/content/[ws]/[project]/document",
      params: { ws: "acme", project: "p1", item: "docs/billing.md", locales: "fr,nb" },
    });
  });

  it("load a page at a time, and list a file once when one is added meanwhile", async () => {
    mockDocuments.mockImplementation(async (_s, { offset }) =>
      offset
        ? page([doc("b", "docs/b.md"), doc("c", "docs/c.md")])
        : page([doc("a", "docs/a.md"), doc("b", "docs/b.md")], { nextOffset: 2 }),
    );
    await list();
    await screen.findByTestId("document-b");
    expect(mockDocuments).toHaveBeenCalledTimes(1);
    await act(async () => screen.getByTestId("document-list").props.onEndReached());
    expect(await screen.findByTestId("document-c")).toBeTruthy();
    expect(screen.getAllByTestId("document-b")).toHaveLength(1);
    expect(mockDocuments).toHaveBeenLastCalledWith(
      { workspace: "acme", project: "p1" },
      { collection: undefined, offset: 2 },
    );
  });

  it("narrow to a collection, or to the files in none", async () => {
    await list();
    await fireEvent.press(await screen.findByTestId("document-collection-c1"));
    await waitFor(() =>
      expect(mockDocuments).toHaveBeenLastCalledWith(expect.anything(), {
        collection: "c1",
        offset: 0,
      }),
    );
    await fireEvent.press(screen.getByText("Not in a collection"));
    await waitFor(() =>
      expect(mockDocuments).toHaveBeenLastCalledWith(expect.anything(), {
        collection: "",
        offset: 0,
      }),
    );
  });

  it("are asked for only once the tab has been on view", async () => {
    startAt({}, false);
    await list();
    expect(mockDocuments).not.toHaveBeenCalled();
    await act(async () => startAt());
    expect(await screen.findByTestId("document-a")).toBeTruthy();
  });

  it("say so when there are none, and when they could not be loaded", async () => {
    mockDocuments.mockResolvedValueOnce(page([], { total: 0, collections: [] }));
    const none = await list();
    expect(await screen.findByText("No documents yet")).toBeTruthy();
    await none.unmount();
    mockDocuments.mockRejectedValueOnce(new TypeError("Network request failed"));
    await list();
    expect(await screen.findByText("Could not load this. Check your connection.")).toBeTruthy();
  });
});

describe("documentsOf", () => {
  it("is empty before the first page", () => {
    expect(documentsOf(undefined)).toEqual([]);
  });
});
