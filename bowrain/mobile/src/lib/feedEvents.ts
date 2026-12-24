// Live feed updates: the workspace event stream (GET /:ws/events?project=). A
// change of a type the feed is filed from refetches the feed's first page, so
// the new entry appears under Today. The stream is closed while the app is in
// the background. The shared client says when a lost one is opened again.
import { changeOf, isFeedSourceEvent } from "@neokapi/bowrain-client";
import { useQueryClient } from "@tanstack/react-query";
import { fetch } from "expo/fetch";
import { useEffect } from "react";
import { AppState } from "react-native";

import { useAuth } from "./auth";
import { feedKey } from "./feed";

/** How long after a relayed event the feed is read: the server files the entry just after. */
const SETTLE_MS = 1500;

/** Keeps a project's feed current while the screen is open. */
export function useFeedEvents(ws: string, project: string): void {
  const { session, client } = useAuth();
  const qc = useQueryClient();
  const signedIn = session !== null;

  useEffect(() => {
    if (!signedIn) return;
    let settle: ReturnType<typeof setTimeout> | null = null;
    const refresh = () => {
      if (settle) return;
      settle = setTimeout(() => {
        settle = null;
        // The first page only: older pages hold no new entries.
        qc.setQueryData(
          feedKey(ws, project),
          (data: { pages: unknown[]; pageParams: unknown[] } | undefined) =>
            data
              ? { pages: data.pages.slice(0, 1), pageParams: data.pageParams.slice(0, 1) }
              : data,
        );
        void qc.invalidateQueries({ queryKey: feedKey(ws, project) });
      }, SETTLE_MS);
    };

    const follow = () =>
      client.follow(`/${encodeURIComponent(ws)}/events?project=${encodeURIComponent(project)}`, {
        fetch,
        // Entries filed while the stream was down.
        onOpen: refresh,
        onEvent: (event) => {
          if (isFeedSourceEvent(changeOf(event)?.type ?? "")) refresh();
        },
      });

    let close: (() => void) | null = follow();
    const sub = AppState.addEventListener("change", (status) => {
      if (status === "active") {
        close ??= follow();
      } else {
        close?.();
        close = null;
      }
    });

    return () => {
      sub.remove();
      close?.();
      if (settle) clearTimeout(settle);
    };
  }, [signedIn, client, ws, project, qc]);
}
