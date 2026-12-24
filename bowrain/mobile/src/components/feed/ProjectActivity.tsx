// A project's feed, how the project changed, newest first, as cards under a
// header per day. A card opens what it links to (a language's deck, or the
// entry's detail); a language chip in a card opens that language's deck. Quiet
// runs are left out and one actor's changes close together fold into one card.
// New entries arrive over the workspace event stream.
import { useQueryClient } from "@tanstack/react-query";
import type { ReactElement } from "react";

import { feedKey, useFeed } from "../../lib/feed";
import { useFeedEvents } from "../../lib/feedEvents";
import { FeedList } from "./FeedList";

export function ProjectActivity({
  ws,
  project,
  header,
}: {
  ws: string;
  project: string;
  header?: ReactElement;
}) {
  const qc = useQueryClient();
  const feed = useFeed(ws, project);
  useFeedEvents(ws, project);
  return (
    <FeedList
      ws={ws}
      project={project}
      feed={feed}
      reload={() => qc.invalidateQueries({ queryKey: feedKey(ws, project) })}
      header={header}
    />
  );
}
