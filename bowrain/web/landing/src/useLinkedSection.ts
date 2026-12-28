import { useLayoutEffect } from "react";

/**
 * Scrolls to the section in the address (`/#pricing`) when the page is opened.
 *
 * The browser looks for the section while the document loads. The sections are
 * rendered after that, so the browser finds none and stays at the top. A reload
 * and the back button are left to the browser, which restores the position.
 */
export function useLinkedSection() {
  useLayoutEffect(() => {
    const id = window.location.hash.slice(1);
    const [entry] = performance.getEntriesByType("navigation") as PerformanceNavigationTiming[];
    if (!id || (entry && entry.type !== "navigate")) return;
    // "instant" overrides the smooth scrolling of the page, which would move
    // past every section above.
    document.getElementById(id)?.scrollIntoView({ behavior: "instant" });
  }, []);
}
