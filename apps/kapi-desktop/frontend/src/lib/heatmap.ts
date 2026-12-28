// Where a person clicks on three of the screens, for a heatmap of each. A click
// is a position in the window: it has no text, no element and no name in it.
import { useEffect, type RefObject } from "react";
import { reportClick } from "../analytics";

/** The names of the screens that have a heatmap. host/telemetry has the same ones. */
export type HeatmapScreen = "home" | "project" | "document";

/** The screens, by the route of their page view (analyticsRoute in places.ts). */
const SCREENS: Readonly<Record<string, HeatmapScreen>> = {
  home: "home",
  "projects/map": "project",
  "projects/content-document": "document",
};

/** The screen of a route, or undefined for a page that has no heatmap. */
export function heatmapScreen(route: string | undefined): HeatmapScreen | undefined {
  return route === undefined ? undefined : SCREENS[route];
}

/** One click on a screen, in pixels of the window. */
export interface ScreenClick {
  screen: HeatmapScreen;
  x: number;
  y: number;
  /** The size of the window. */
  width: number;
  height: number;
}

/** A dialog, a popover or a tour, which cover a part of the screen. */
const OVER_THE_SCREEN = '[role="dialog"], [role="alertdialog"]';

/**
 * Report the clicks inside `area` while `screen` is on view and nothing is open
 * over it. The rail and the tabs are outside `area`, and so is every menu: React
 * draws it in the body of the document. The position is the one in the window,
 * also when the page is scrolled.
 */
export function useHeatmap(
  area: RefObject<HTMLElement | null>,
  screen: HeatmapScreen | undefined,
): void {
  useEffect(() => {
    const element = area.current;
    if (!element || !screen) return;
    const onClick = (event: MouseEvent) => {
      // A key press on a button makes a click event too, with no position.
      if (event.button !== 0 || event.detail === 0) return;
      if (document.querySelector(OVER_THE_SCREEN)) return;
      reportClick({
        screen,
        x: Math.round(event.clientX),
        y: Math.round(event.clientY),
        width: window.innerWidth,
        height: window.innerHeight,
      });
    };
    // The capture phase, so a click counts that the page handles and stops.
    element.addEventListener("click", onClick, true);
    return () => element.removeEventListener("click", onClick, true);
  }, [area, screen]);
}
