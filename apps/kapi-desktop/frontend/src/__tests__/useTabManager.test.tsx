import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "./testUtils";
import { Events } from "@wailsio/runtime";

import { api } from "../hooks/useApi";
import { useTabManager } from "../hooks/useTabManager";
import { ErrorProvider } from "../components/ErrorBanner";

const wrapper = ({ children }: { children: ReactNode }) => (
  <ErrorProvider>{children}</ErrorProvider>
);

const TAB = { id: "tab-1", name: "KapiMart", path: "/fakehome/src/kapimart/kapi.yaml" };

function stubBackend({ empty = false, preset = "" } = {}) {
  vi.spyOn(api, "getSessionState").mockResolvedValue({
    lastOpenProjects: [],
    activeProject: "",
  });
  vi.spyOn(api, "saveSessionState").mockResolvedValue(null);
  vi.spyOn(api, "openProject").mockResolvedValue(TAB);
  vi.spyOn(api, "getProject").mockResolvedValue({ version: "v1", name: "KapiMart" });
  vi.spyOn(api, "isEmptyProject").mockResolvedValue(empty);
  vi.spyOn(api, "detectPreset").mockResolvedValue(preset);
  vi.spyOn(api, "checkProjectPlugins").mockResolvedValue({ satisfied: true, issues: [] });
}

describe("where a project tab lands", () => {
  beforeEach(() => stubBackend());
  afterEach(() => vi.restoreAllMocks());

  it("opens a project on its Home", async () => {
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openRecent(TAB.path));
    await waitFor(() => expect(result.current.activeTab?.view).toBe("home:overview"));
    expect(result.current.effectiveView).toBe("home:overview");
  });

  it("opens a project on the page a caller names", async () => {
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openRecent(TAB.path, "review:suggestions"));
    await waitFor(() => expect(result.current.activeTab?.view).toBe("review:suggestions"));
  });

  it("moves a tab that is already open to the page a caller names", async () => {
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openRecent(TAB.path));
    act(() => result.current.navigate("content:checks"));
    await act(() => result.current.openRecent(TAB.path, "review:suggestions"));
    expect(result.current.tabs).toHaveLength(1);
    expect(result.current.activeTab?.view).toBe("review:suggestions");
  });

  it("opens a project with no folder here on its context", async () => {
    vi.spyOn(api, "openWorkspaceContext").mockResolvedValue({
      id: "tab-9",
      name: "Field guide",
      path: "",
      context_only: true,
    });
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openWorkspaceContext("prj_field"));
    expect(result.current.effectiveView).toBe("context");
  });
});

describe("All projects", () => {
  beforeEach(() => stubBackend());
  afterEach(() => vi.restoreAllMocks());

  it("is picked while no project is open, on its home", async () => {
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await waitFor(() => expect(result.current.restoring).toBe(false));
    expect(result.current.allProjects).toBe(true);
    expect(result.current.effectiveView).toBe("home:overview");
  });

  it("keeps its page and leaves the project's where it is", async () => {
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openRecent(TAB.path, "content:checks"));
    expect(result.current.allProjects).toBe(false);

    act(() => result.current.selectAllProjects());
    act(() => result.current.navigate("home:activity"));
    expect(result.current.effectiveView).toBe("home:activity");
    // The project stays in front underneath, so its files keep being read.
    expect(result.current.activeTabID).toBe(TAB.id);

    act(() => result.current.selectTab(TAB.id));
    expect(result.current.effectiveView).toBe("content:checks");
    act(() => result.current.selectAllProjects());
    expect(result.current.effectiveView).toBe("home:activity");
  });

  it("is picked by an address that starts with all:, from a project's page", async () => {
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openRecent(TAB.path, "settings:general"));
    act(() => result.current.navigate("all:settings:credentials"));
    expect(result.current.allProjects).toBe(true);
    expect(result.current.effectiveView).toBe("settings:credentials");
    expect(result.current.activeTab?.view).toBe("settings:general");
  });

  it("gives way to a project brought forward on one of its pages", async () => {
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openRecent(TAB.path));
    act(() => result.current.selectAllProjects());
    act(() => result.current.openTabOn(TAB.id, "settings:assistants"));
    expect(result.current.allProjects).toBe(false);
    expect(result.current.effectiveView).toBe("settings:assistants");
  });

  it("is back on its home when the last project closes", async () => {
    vi.spyOn(api, "closeProject").mockResolvedValue(null);
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openRecent(TAB.path));
    act(() => result.current.navigate("all:settings"));
    act(() => result.current.closeTab(TAB.id));
    await waitFor(() => expect(result.current.tabs).toHaveLength(0));
    expect(result.current.allProjects).toBe(true);
    expect(result.current.effectiveView).toBe("home:overview");
  });
});

describe("a folder opened without a recipe", () => {
  beforeEach(() => stubBackend());
  afterEach(() => vi.restoreAllMocks());

  it("marks the tab once the backend writes its recipe", async () => {
    vi.mocked(Events.On).mockClear();
    vi.spyOn(api, "openProject").mockResolvedValue({ ...TAB, recipe_written: false });
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await act(() => result.current.openRecent("/fakehome/src/kapimart"));
    expect(result.current.activeTab?.info.recipe_written).toBe(false);

    const call = vi.mocked(Events.On).mock.calls.find((c) => c[0] === "project:recipe-written");
    expect(call).toBeDefined();
    act(() => (call![1] as (e: { data: unknown }) => void)({ data: { tabID: TAB.id } }));
    expect(result.current.activeTab?.info.recipe_written).toBe(true);
  });
});

describe("restoring the remembered session", () => {
  beforeEach(() => stubBackend());
  afterEach(() => vi.restoreAllMocks());

  it("stays restoring until the remembered tab is back", async () => {
    vi.spyOn(api, "getSessionState").mockResolvedValue({
      lastOpenProjects: [TAB.path],
      activeProject: TAB.path,
    });
    const seen: Array<{ restoring: boolean; tabs: number }> = [];
    const { result } = renderHook(
      () => {
        const tm = useTabManager();
        seen.push({ restoring: tm.restoring, tabs: tm.tabs.length });
        return tm;
      },
      { wrapper },
    );
    expect(result.current.restoring).toBe(true);
    await waitFor(() => expect(result.current.restoring).toBe(false));
    expect(result.current.tabs).toHaveLength(1);
    expect(seen.some((s) => !s.restoring && s.tabs === 0)).toBe(false);
  });

  it("ends restoring when there is nothing to reopen", async () => {
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await waitFor(() => expect(result.current.restoring).toBe(false));
    expect(result.current.tabs).toHaveLength(0);
  });
});

describe("a folder handed to the app as it starts", () => {
  const OUTSIDE = { id: "tab-2", name: "site", path: "/fakehome/src/site/kapi.yaml" };
  beforeEach(() => stubBackend());
  afterEach(() => vi.restoreAllMocks());

  it("is shown in front of the remembered session", async () => {
    vi.spyOn(api, "getSessionState").mockResolvedValue({
      lastOpenProjects: [TAB.path],
      activeProject: TAB.path,
    });
    vi.spyOn(api, "listTabs").mockResolvedValue([TAB, OUTSIDE]);
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await waitFor(() => expect(result.current.restoring).toBe(false));
    expect(result.current.tabs.map((t) => t.info.id)).toEqual([TAB.id, OUTSIDE.id]);
    expect(result.current.activeTab?.info.id).toBe(OUTSIDE.id);
    expect(result.current.effectiveView).toBe("home:overview");
  });

  it("is shown in place of the home when nothing was remembered", async () => {
    vi.spyOn(api, "listTabs").mockResolvedValue([OUTSIDE]);
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await waitFor(() => expect(result.current.restoring).toBe(false));
    expect(result.current.tabs.map((t) => t.info.id)).toEqual([OUTSIDE.id]);
    expect(result.current.activeTab?.info.id).toBe(OUTSIDE.id);
    expect(result.current.effectiveView).toBe("home:overview");
  });

  it("leaves the remembered session as it was when nothing came from outside", async () => {
    vi.spyOn(api, "getSessionState").mockResolvedValue({
      lastOpenProjects: [TAB.path],
      activeProject: TAB.path,
    });
    vi.spyOn(api, "listTabs").mockResolvedValue([TAB]);
    const { result } = renderHook(() => useTabManager(), { wrapper });
    await waitFor(() => expect(result.current.restoring).toBe(false));
    expect(result.current.tabs).toHaveLength(1);
    expect(result.current.activeTab?.info.id).toBe(TAB.id);
  });
});
