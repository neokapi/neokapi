// The parts of a tab: two views of one subject behind a switch at the top of
// the tab's first screen. The part on view is in the route, as `part`, so a
// link from another screen can open the tab on the part it means.
import { router, useIsFocused, useLocalSearchParams } from "expo-router";
import { useState } from "react";

/** The part on view, `opens` until the route names one, and the way to change it. */
export function usePart<P extends string>(
  parts: readonly P[],
  opens: P,
): [part: P, setPart: (part: P) => void] {
  const { part } = useLocalSearchParams<{ part?: string }>();
  return [parts.find((p) => p === part) ?? opens, (next) => router.setParams({ part: next })];
}

/**
 * Whether the screen has been on view. The tab bar draws every tab when the
 * app starts, so a tab whose first read is a large one waits for this.
 */
export function useOpened(): boolean {
  const focused = useIsFocused();
  const [opened, setOpened] = useState(focused);
  if (focused && !opened) setOpened(true);
  return opened;
}

/** Opens the Content tab on the languages of the project opened last. */
export function openLanguages(): void {
  router.dismissTo({ pathname: "/content", params: { part: "languages" } });
}
