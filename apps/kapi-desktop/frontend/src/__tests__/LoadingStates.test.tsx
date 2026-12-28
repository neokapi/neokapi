import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor } from "./testUtils";

import { api } from "../hooks/useApi";
import { ErrorProvider } from "../components/ErrorBanner";
import { AIModelPromptDialog } from "../components/AIModelPromptDialog";
import { AssistantsPage } from "../components/AssistantsPage";
import { ChooseProject } from "../components/ChooseProject";
import { ContextAtlasView } from "../components/ContextAtlasView";
import { CredentialsPage } from "../components/CredentialsPage";
import { DocumentsPage } from "../components/DocumentsPage";
import { FormatsPage } from "../components/FormatsPage";
import { LocaleSettings } from "../components/LocaleSettings";
import { MemoriesPage } from "../components/MemoriesPage";
import { OverviewPage } from "../components/OverviewPage";
import { PluginManager } from "../components/PluginManager";
import { ProjectPresetPage } from "../components/ProjectPresetPage";
import { RulesFilesView } from "../components/RulesFilesView";
import { SettingsPage } from "../components/SettingsPage";
import { SharePanel } from "../components/SharePanel";
import { TermsPage } from "../components/TermsPage";
import { TranslationStatusPanel } from "../components/TranslationStatusPanel";
import { WhatChanged } from "../components/WhatChanged";

const nothing = () => {};

/** Each page, with the calls it waits for before it has content. */
const PAGES: [name: string, calls: (keyof typeof api)[], page: ReactElement][] = [
  [
    "Overview",
    ["overviewSummary"],
    <OverviewPage
      tabID="t1"
      projectName="KapiMart"
      languages
      onNavigate={nothing}
      onOpenReview={nothing}
    />,
  ],
  [
    "Documents",
    ["overviewSummary"],
    <DocumentsPage tabID="t1" onNavigate={nothing} onOpenDocument={nothing} />,
  ],
  ["What changed", ["contextFeed"], <WhatChanged projectKey={null} onOpen={nothing} />],
  [
    "Assistants",
    ["assistantsView"],
    <AssistantsPage
      tabID="t1"
      projectName="KapiMart"
      onShowReads={nothing}
      onOpenSession={nothing}
    />,
  ],
  ["Rules files", ["rulesFiles"], <RulesFilesView tabID="t1" />],
  ["Sharing", ["shareView"], <SharePanel tabID="t1" projectName="KapiMart" />],
  ["Terms of a project", ["getProjectHandles"], <TermsPage tabID="t1" />],
  ["Content memory of a project", ["getProjectHandles"], <MemoriesPage tabID="t1" />],
  ["Atlas", ["projectContextAtlas"], <ContextAtlasView tabID="t1" />],
  [
    "Choose a project",
    [],
    <ChooseProject place="home" workspace={null} onChoose={nothing} onOpenFolder={nothing} />,
  ],
  ["General settings", ["getSettings"], <SettingsPage section="general" />],
  ["Languages", ["getSettings", "getAllLocales"], <LocaleSettings />],
  ["Plugins", ["listPlugins"], <PluginManager />],
  ["Formats", ["listFormats"], <FormatsPage />],
  ["Translation status", ["getProjectStatus"], <TranslationStatusPanel tabID="t1" />],
  [
    "Presets of a project",
    ["listPresets"],
    <ProjectPresetPage tabID="t1" detectedPreset="" onApplied={nothing} onSkip={nothing} />,
  ],
  [
    "Choose a model",
    ["listAIModels"],
    <AIModelPromptDialog open onResolved={nothing} onCancel={nothing} />,
  ],
  ["AI models", ["listAIModels", "listProviders", "listProviderTypes"], <CredentialsPage />],
];

afterEach(() => {
  vi.restoreAllMocks();
});

/** The calls never return, so the page stays in its first load. */
function neverReturns(calls: (keyof typeof api)[]) {
  const backend: Record<string, (...args: never[]) => Promise<unknown>> = api;
  for (const call of calls) {
    vi.spyOn(backend, call).mockReturnValue(new Promise(nothing));
  }
}

describe("the first load of a page", () => {
  it.each(PAGES)("%s shows the shape of its content and no spinner", (_name, calls, page) => {
    neverReturns(calls);
    render(<ErrorProvider>{page}</ErrorProvider>);
    expect(screen.getAllByText("Loading").length).toBeGreaterThan(0);
    expect(document.body.querySelector("[data-slot='skeleton']")).not.toBeNull();
    expect(document.body.querySelector(".animate-spin")).toBeNull();
  });

  it("does not tell a project that it has no terms before that is known", async () => {
    neverReturns(["getProjectHandles"]);
    vi.spyOn(api, "listNamedTerms").mockResolvedValue([]);
    render(
      <ErrorProvider>
        <TermsPage tabID="t1" />
      </ErrorProvider>,
    );
    await waitFor(() => expect(api.listNamedTerms).toHaveBeenCalled());
    expect(screen.queryByText("This project has no terms store")).toBeNull();
    expect(screen.queryByRole("button", { name: "New Terms" })).toBeNull();
  });

  it.each([
    ["Terms", "getTermsStats", <TermsPage tabID="t1" />, "3 concepts"],
    ["Content memory", "getMemoryStats", <MemoriesPage tabID="t1" />, "3 entries"],
  ] as const)(
    "%s has the line below its title in each step, so that the list stays in place",
    async (title, stats, page, count) => {
      let handles: (value: never) => void = nothing;
      let counted: (value: never) => void = nothing;
      vi.spyOn(api, "getProjectHandles").mockReturnValue(new Promise((r) => (handles = r)));
      const asked = vi.spyOn(api, stats).mockReturnValue(new Promise((r) => (counted = r)));
      render(<ErrorProvider>{page}</ErrorProvider>);
      /** What is below the title: a grey shape, or a text. */
      const below = () => {
        const line = screen.getByRole("heading", { level: 1, name: title }).parentElement!
          .nextElementSibling;
        if (!line) return "nothing";
        return line.querySelector("[data-slot='skeleton']") ? "shape" : line.textContent;
      };
      expect(below()).toBe("shape");
      handles({ tabID: "t1", memoryHandle: "m1", termsHandle: "t1" } as never);
      await waitFor(() => expect(asked).toHaveBeenCalled());
      expect(below()).toBe("shape");
      counted({ count: 3, entry_count: 3 } as never);
      await waitFor(() => expect(below()).toBe(count));
    },
  );

  it("shows no count of plugins before the list is there", () => {
    neverReturns(["listPlugins"]);
    render(
      <ErrorProvider>
        <PluginManager />
      </ErrorProvider>,
    );
    expect(screen.getByRole("tab", { name: "Installed" })).toBeTruthy();
  });
});
