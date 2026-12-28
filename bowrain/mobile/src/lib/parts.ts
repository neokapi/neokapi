// The parts of a tab: two views of one subject behind a switch at the top of
// the tab's first screen. The part on view is in the route, as `part`, so a
// link from another screen can open the tab on the part it means. In a wide
// window the list beside the detail shows the part, and it stays in the route of
// the first screen, which is under whatever the detail has open.
import { router, useIsFocused, useLocalSearchParams, useNavigation } from "expo-router";
import { useEffect, useState } from "react";

import { closePages, useListPane, useSharePart } from "../components/Pane";

/**
 * The part on view, `opens` until the route names one, and the way to change it.
 * With `closes`, a change from the list beside the detail closes the pages of
 * the detail, for a tab whose detail belongs to its part.
 */
export function usePart<P extends string>(
  parts: readonly P[],
  opens: P,
  { closes = false }: { closes?: boolean } = {},
): [part: P, setPart: (part: P) => void] {
  const route = useLocalSearchParams<{ part?: string }>();
  const pane = useListPane();
  const share = useSharePart();
  const navigation = useNavigation();
  const named = pane ? pane.part : route.part;
  const part = parts.find((p) => p === named) ?? opens;
  useEffect(() => {
    share?.({
      part,
      setPart: (next) => {
        if (closes) closePages(navigation, navigation.getState());
        navigation.setParams({ part: next } as never);
      },
    });
  }, [share, part, closes, navigation]);
  const setPart = pane ? pane.setPart : (next: P) => router.setParams({ part: next });
  return [part, setPart];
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
