// Opening something from the project's map, one of its lenses or its search. In
// a wide window its page takes the place of the one beside them.
import type { RelationSubject } from "@neokapi/bowrain-client";
import { useCallback } from "react";

import { openNode, refString } from "../../lib/explore";
import { useOpensOn } from "../../lib/lastOpened";
import { useOpenBeside, useOpenDetail } from "../Pane";

export function useOpenNode(ws: string, project: string) {
  const openDetail = useOpenDetail();
  /** The thing whose page is beside the map. */
  const openRef = useOpenBeside("ref", project, useOpensOn("context", { ws, project })?.ref);
  const open = useCallback(
    (ref: RelationSubject) =>
      openDetail(() => openNode(ws, project, ref), refString(ref) === openRef),
    [openDetail, ws, project, openRef],
  );
  return { open, openRef };
}
