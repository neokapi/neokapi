import { useEffect, useState } from "react";
import { createMemoryHistory } from "@tanstack/react-router";
import { QueryClient } from "@tanstack/react-query";
import type { ApiAdapter } from "@neokapi/ui";
import { BowrainApp } from "../BowrainApp";
import { sampleApi } from "./sample-workspace";

export interface AppPageProps {
  /** The address of the page, such as "/acme/review?project=help". */
  path: string;
  /** Answers in place of the ones of the sample workspace, for this story. */
  api?: Partial<ApiAdapter>;
  /** The text of a button to press once the page is there, such as "Review plan". */
  press?: string;
  /** Keeps the answers of the server. A test passes its own to see when the page has them all. */
  queryClient?: QueryClient;
}

/**
 * A page of the web app at its address, drawn by the app itself: the router, the
 * navigation around the page and the page. Only the server is invented
 * (sample-workspace.ts), so a page in Storybook cannot differ from the page that
 * people see.
 */
export function AppPage({ path, api, press, queryClient }: AppPageProps) {
  const [app] = useState(() => ({
    api: sampleApi(api),
    history: createMemoryHistory({ initialEntries: [path] }),
    queryClient:
      queryClient ??
      new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } }),
  }));
  useEffect(() => {
    if (!press) return;
    const observer = new MutationObserver(() => {
      const button = [...document.querySelectorAll<HTMLElement>("button")].find(
        (b) => b.textContent?.trim() === press,
      );
      if (!button) return;
      observer.disconnect();
      button.click();
    });
    observer.observe(document.body, { childList: true, subtree: true });
    return () => observer.disconnect();
  }, [press]);
  return (
    <div className="bg-background text-foreground h-screen">
      <BowrainApp {...app} />
    </div>
  );
}

/**
 * Draws a page story in the theme of the Storybook toolbar. The app keeps the
 * theme a person picked and applies it itself, so the toolbar's theme is stored as
 * that choice before the page is drawn.
 */
export function drawPage(args: AppPageProps, { globals }: { globals: Record<string, unknown> }) {
  const theme = globals.theme === "light" ? "light" : "dark";
  localStorage.setItem("neokapi-theme", theme);
  document.cookie = `neokapi-theme=${theme};path=/;samesite=lax`;
  return <AppPage key={theme} {...args} />;
}
