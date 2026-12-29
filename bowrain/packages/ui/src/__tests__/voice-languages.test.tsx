import { describe, it, expect, vi } from "vite-plus/test";
import { useState } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import type { ApiAdapter } from "../api/adapter";
import { LanguagesEditor } from "../voice/LanguagesEditor";
import type { LocaleOverride, StyleRules } from "../voice/types";

const style: StyleRules = {
  active_voice: true,
  sentence_length: "short",
  person_pov: "second",
  contractions: "always",
  prohibited_patterns: [{ regex: "\\bsimply\\b", description: "Filler." }],
};

function setup(initial: Record<string, LocaleOverride>) {
  const onChange = vi.fn();
  function Editor() {
    const [locales, setLocales] = useState(initial);
    return (
      <LanguagesEditor
        locales={locales}
        style={style}
        onChange={(next) => {
          setLocales(next);
          onChange(next);
        }}
      />
    );
  }
  const api = {
    getKnownLocales: vi.fn().mockResolvedValue([{ code: "de", display_name: "German" }]),
  } as unknown as ApiAdapter;
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={api}>
        <Editor />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { user: userEvent.setup(), latest: () => onChange.mock.lastCall?.[0] };
}

describe("LanguagesEditor", () => {
  it("shows whether a pattern list is the language's own or the voice's", () => {
    setup({
      de: { prohibited_patterns: [{ regex: "\\beinfach\\b", description: "Füllwort." }] },
      nb: { prohibited_patterns: [] },
      fr: {},
    });
    const own = (code: string) =>
      within(screen.getByTestId(`voice-language-${code}`)).getByRole("switch", {
        name: /Prohibited Patterns/,
      });
    expect(own("de")).toBeChecked();
    expect(screen.getByDisplayValue("Füllwort.")).toBeInTheDocument();
    expect(own("nb")).toBeChecked();
    expect(screen.getByTestId("voice-language-nb")).toHaveTextContent(
      "No pattern applies in this language.",
    );
    expect(own("fr")).not.toBeChecked();
    expect(screen.getByTestId("voice-language-fr")).toHaveTextContent(
      "The voice's list applies in this language.",
    );
  });

  it("gives a language an own list and takes it back", async () => {
    const { user, latest } = setup({ de: { formality: "casual" } });
    const own = screen.getByRole("switch", { name: /Prohibited Patterns/ });
    await user.click(own);
    expect(latest()).toEqual({ de: { formality: "casual", prohibited_patterns: [] } });
    await user.click(own);
    expect(latest().de.prohibited_patterns).toBeUndefined();
  });

  it("adds a language and removes it", async () => {
    const { user, latest } = setup({});
    await user.click(await screen.findByPlaceholderText("Add a language"));
    await user.click(await screen.findByRole("option", { name: "German (de)" }));
    expect(latest()).toEqual({ de: {} });
    await user.click(screen.getByRole("button", { name: "Remove" }));
    expect(latest()).toEqual({});
  });

  it("keeps a value that is not in the list", () => {
    setup({ de: { formality: "informal" } });
    expect(screen.getByRole("combobox", { name: "Formality" })).toHaveTextContent("informal");
  });
});
