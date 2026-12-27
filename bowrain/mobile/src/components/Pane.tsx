// A column of the window. What a pane holds measures itself by the pane
// (usePaneWidth), so a map, a table or a swipe has the same proportions in a
// column of a wide window as on a phone.
import { router, useGlobalSearchParams } from "expo-router";
import { createContext, use, useCallback, useMemo, type ReactNode } from "react";
import { useWindowDimensions } from "react-native";

import { routeValue } from "../lib/routeParams";
import { isWide, READABLE } from "../lib/wide";

/** The part a tab shows, and the way to change it (lib/parts.ts). */
export interface PanePart {
  part?: string;
  setPart: (part: string) => void;
}

interface PaneValue {
  width: number;
  /** Set in the list beside a detail. */
  list?: PanePart;
  /** Set in the detail: tells the list which part the tab's first screen has. */
  sharePart?: (part: PanePart) => void;
}

const PaneContext = createContext<PaneValue | null>(null);

type RouteParams = Record<string, string | string[] | undefined>;

/** The parameters of the route in the detail, for the list beside it. */
const OpenContext = createContext<RouteParams | null>(null);

export function Pane({
  width,
  sharePart,
  children,
}: {
  width: number;
  sharePart?: (part: PanePart) => void;
  children: ReactNode;
}) {
  const value = useMemo(() => ({ width, sharePart }), [width, sharePart]);
  return <PaneContext value={value}>{children}</PaneContext>;
}

/** The pane of a list whose rows open in the pane beside it. */
export function ListPane({
  width,
  part,
  setPart,
  children,
}: PanePart & { width: number; children: ReactNode }) {
  const value = useMemo(() => ({ width, list: { part, setPart } }), [width, part, setPart]);
  const open = useGlobalSearchParams();
  return (
    <PaneContext value={value}>
      <OpenContext value={open}>{children}</OpenContext>
    </PaneContext>
  );
}

/** The width a screen has: its pane's, or the window's outside of one. */
export function usePaneWidth(): number {
  const { width } = useWindowDimensions();
  return use(PaneContext)?.width ?? width;
}

/** The width a scrolling column has in its pane (the class `readable`). */
export function useColumnWidth(): number {
  return Math.min(usePaneWidth(), READABLE);
}

/** Whether the window has two columns. */
export function useWide(): boolean {
  return isWide(useWindowDimensions().width);
}

/** The list pane this is drawn in, or undefined outside of one. */
export function useListPane() {
  return use(PaneContext)?.list;
}

/**
 * A parameter of the route open beside this list, which its rows compare
 * themselves with to mark the open one. Undefined where no detail is beside it.
 */
export function useOpenParam(name: string): string | undefined {
  return routeValue(use(OpenContext)?.[name]);
}

/** Tells the list beside this detail which part to show, where there is one. */
export function useSharePart() {
  return use(PaneContext)?.sharePart;
}

/**
 * Opens a row's detail. From a list beside its detail the new one takes the
 * place of what the detail shows, so Back never walks through the rows opened
 * before. Anywhere else it opens over the list.
 */
export function useOpenDetail(): (open: () => void) => void {
  const beside = useListPane() !== undefined;
  return useCallback(
    (open) => {
      if (beside && router.canDismiss()) router.dismissAll();
      open();
    },
    [beside],
  );
}
