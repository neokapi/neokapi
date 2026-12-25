// Words typed into a text and not saved: each way off the page that holds them
// asks first, and a way that keeps the page does not.

import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { render, screen, waitFor } from "./testUtils";
import { ErrorProvider } from "../components/ErrorBanner";
import { TypedTextProvider, useHeldText } from "../context/TypedTextContext";
import { api } from "../hooks/useApi";
import { useTabManager } from "../hooks/useTabManager";

const tabs = ["compass", "northsea"].map((name) => ({
  id: name,
  name,
  path: `/p/${name}/kapi.yaml`,
}));
const PAGE = "content:document:a.md";

function Text() {
  const [words, setWords] = useState("");
  useHeldText("compass", words !== "");
  return <input value={words} onChange={(e) => setWords(e.target.value)} />;
}

/** Two open projects. The first has a page with a text to write in. */
function Tabs() {
  const t = useTabManager();
  const at = `${t.allProjects ? "all" : t.activeTabID} ${t.effectiveView}`;
  const ways: Record<string, () => void> = {
    write: () => t.openTabOn("compass", PAGE),
    "this project": () => t.selectTab("compass"),
    "another project": () => t.selectTab("northsea"),
    "all projects": () => t.selectAllProjects(),
    "another page": () => t.navigate("content:checks"),
    "a page of another project": () => t.openTabOn("northsea", "content:checks"),
  };
  return (
    <>
      <output>{at}</output>
      {Object.entries(ways).map(([name, go]) => (
        <button key={name} onClick={go}>
          {name}
        </button>
      ))}
      {at === `compass ${PAGE}` && <Text />}
    </>
  );
}

const where = () => document.querySelector("output")!.textContent;
const press = (name: string) => userEvent.click(screen.getByRole("button", { name }));

beforeEach(async () => {
  vi.spyOn(api, "getSessionState").mockResolvedValue({ lastOpenProjects: [], activeProject: "" });
  vi.spyOn(api, "saveSessionState").mockResolvedValue(null);
  vi.spyOn(api, "listTabs").mockResolvedValue(tabs);
  vi.spyOn(api, "getProject").mockImplementation(async (id) => ({ version: "v1", name: id }));
  vi.spyOn(api, "checkProjectPlugins").mockResolvedValue({ satisfied: true, issues: [] });
  render(
    <ErrorProvider>
      <TypedTextProvider>
        <Tabs />
      </TypedTextProvider>
    </ErrorProvider>,
  );
  await waitFor(() => expect(where()).toMatch(/^(compass|northsea) /));
  await press("write");
  expect(where()).toBe(`compass ${PAGE}`);
});
afterEach(() => vi.restoreAllMocks());

describe("words that are not saved", () => {
  const ways = [
    ["another project", /^northsea /],
    ["all projects", /^all /],
    ["another page", /^compass content:checks$/],
    ["a page of another project", /^northsea content:checks$/],
  ] as const;

  it.each(ways)("ask before %s takes their page away", async (way, there) => {
    await userEvent.type(screen.getByRole("textbox"), "new");
    await press(way);
    expect(screen.getByRole("dialog", { name: "Leave without saving?" })).toBeInTheDocument();
    // Enter keeps the words.
    expect(screen.getByRole("button", { name: "Stay" })).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByRole("textbox")).toHaveValue("new");

    await press(way);
    await press("Leave");
    expect(where()).toMatch(there);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("stay where they are when their own project is picked again", async () => {
    await userEvent.type(screen.getByRole("textbox"), "new");
    await press("this project");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByRole("textbox")).toHaveValue("new");
  });

  it("are the only thing that asks", async () => {
    await press("another page");
    expect(where()).toBe("compass content:checks");
    await press("write");
    await userEvent.type(screen.getByRole("textbox"), "n");
    await userEvent.clear(screen.getByRole("textbox"));
    await press("another project");
    expect(where()).toMatch(/^northsea /);
  });
});
