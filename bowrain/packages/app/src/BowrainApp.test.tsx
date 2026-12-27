import type { ApiAdapter } from "@neokapi/ui";
import { setTranslations } from "@neokapi/i18n-react/runtime";
import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { BowrainApp } from "./BowrainApp";
import { UI_LOCALE_STORAGE_KEY } from "./i18n";

// A route drawn before the catalog has loaded stays in English: the router does
// not draw it again when the dictionary changes.
describe("the first page of the app", () => {
  const api = {} as ApiAdapter;
  let answer: (response: Response) => void;

  beforeEach(() => {
    window.history.replaceState(null, "", "/pricing");
    vi.stubGlobal("fetch", () => new Promise<Response>((resolve) => (answer = resolve)));
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    setTranslations("en", {});
    window.history.replaceState(null, "", "/");
  });

  it("is drawn at once in English", async () => {
    render(<BowrainApp api={api} />);
    expect(await screen.findByRole("heading", { level: 1 })).toBeInTheDocument();
  });

  it.each([
    ["the texts of another language are there", () => new Response('{"key":"Priser"}')],
    ["their file did not load", () => new Response("<Error/>", { status: 403 })],
  ])("is drawn when %s", async (_, response) => {
    localStorage.setItem(UI_LOCALE_STORAGE_KEY, "nb");
    render(<BowrainApp api={api} />);
    // Long enough for a page that does not wait to be drawn.
    await expect(screen.findByRole("heading", { level: 1 })).rejects.toThrow();
    answer(response());
    await waitFor(() => expect(screen.getByRole("heading", { level: 1 })).toBeInTheDocument());
  });

  it("is drawn in English when the texts take too long", async () => {
    localStorage.setItem(UI_LOCALE_STORAGE_KEY, "nb");
    render(<BowrainApp api={api} />);
    const heading = await screen.findByRole("heading", { level: 1 }, { timeout: 3_000 });
    expect(heading).toHaveTextContent("Simple, transparent pricing");
  });
});
