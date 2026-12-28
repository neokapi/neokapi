// A column of the window. What a pane holds measures itself by the pane
// (usePaneWidth), so a map, a table or a swipe has the same proportions in a
// column of a wide window as on a phone.
import { useGlobalSearchParams, useNavigation, useRoute } from "expo-router";
import { StackActions, type NavigationAction } from "expo-router/react-navigation";
import { createContext, use, useCallback, useEffect, useMemo, useRef, type ReactNode } from "react";
import { useWindowDimensions } from "react-native";

import type { RecentProject } from "../lib/recentProject";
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

/** The parameters of the page open in the detail, for the list beside it. */
const OpenContext = createContext<RouteParams | null>(null);

const NOTHING_OPEN: RouteParams = {};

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

/**
 * The pane of a list whose rows open in the pane beside it. The tab's route
 * keeps the parameters of a page that is closed, so they count only while a
 * page is open (`hasPage`).
 */
export function ListPane({
  width,
  part,
  setPart,
  hasPage,
  children,
}: PanePart & { width: number; hasPage: boolean; children: ReactNode }) {
  const value = useMemo(() => ({ width, list: { part, setPart } }), [width, part, setPart]);
  const params = useGlobalSearchParams();
  return (
    <PaneContext value={value}>
      <OpenContext value={hasPage ? params : NOTHING_OPEN}>{children}</OpenContext>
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

/**
 * What is open beside a list of this project, as a parameter of its route: the
 * page opened from the list, or else `first`, what the tab opens on. Undefined
 * for a page of another project, and where no detail is beside the list.
 */
export function useOpenBeside(
  name: string,
  project: string,
  first: string | undefined,
): string | undefined {
  const params = use(OpenContext);
  if (!params) return undefined;
  const at = routeValue(params.project);
  if (at === undefined) return first;
  return at === project ? routeValue(params[name]) : undefined;
}

/** Tells the list beside this detail which part to show, where there is one. */
export function useSharePart() {
  return use(PaneContext)?.sharePart;
}

/** A stack in the state of the navigator around it. */
interface StackState {
  key?: string;
  routes: readonly unknown[];
}

/**
 * Closes the pages over the first one of this stack, and of no other. The router's
 * dismissAll closes those of the stack around it when this one has none.
 */
export function closePages(
  navigation: { dispatch: (action: NavigationAction) => void },
  stack: StackState | undefined,
): void {
  if (!stack?.key || stack.routes.length < 2) return;
  navigation.dispatch({ ...StackActions.popToTop(), target: stack.key });
}

/**
 * Opens a row's detail. From a list beside its detail the new one takes the
 * place of what the detail shows, so Back never walks through the rows opened
 * before, and a row that is open beside the list already changes nothing.
 * Anywhere else it opens over the list.
 */
export function useOpenDetail(): (open: () => void, isOpen?: boolean) => void {
  const beside = useListPane() !== undefined;
  // A list beside its detail is drawn by the tab's layout, so its route is the tab.
  const navigation = useNavigation();
  const { key } = useRoute();
  return useCallback(
    (open, isOpen = false) => {
      if (beside && isOpen) return;
      if (beside) {
        const tab = navigation.getState()?.routes.find((route) => route.key === key);
        closePages(navigation, tab?.state);
      }
      open();
    },
    [beside, navigation, key],
  );
}

/**
 * Called by the first screen of a tab whose list shows one project. In a wide
 * window the pages over it close when the person changes the project, so the
 * list and the page beside it are of the same one. A page of the new project
 * stays open.
 */
export function useClosesWithProject(recent: RecentProject | null): void {
  const navigation = useNavigation();
  const firstScreen = useListPane() === undefined;
  const wide = useWide() && firstScreen;
  const ws = recent?.ws;
  const project = recent?.project;
  const shown = useRef({ ws, project });
  useEffect(() => {
    const before = shown.current;
    shown.current = { ws, project };
    if (!wide || !project || !before.project) return;
    if (before.ws === ws && before.project === project) return;
    const stack = navigation.getState();
    if (!stack?.index) return;
    const open = stack.routes[stack.index].params as RouteParams | undefined;
    if (routeValue(open?.ws) === ws && routeValue(open?.project) === project) return;
    closePages(navigation, stack);
  }, [navigation, wide, ws, project]);
}
