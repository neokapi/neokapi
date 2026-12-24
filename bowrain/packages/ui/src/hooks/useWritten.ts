import { useCallback, useEffect, useState } from "react";
import type { ChangeSender } from "@neokapi/editor";

import type { TargetSaveResult } from "../components/TargetEditor";

/**
 * The translation as it stands in an open editor, once the person has changed
 * it. A save that is held leaves the editor open, so they can type on, and the
 * prompt shows and saves what they have written by then. What a rule found was
 * about the words it was given: other words put its prompt away.
 *
 * `editor` names the editor that is open. Another one has nothing written yet.
 */
export function useWritten(sender: ChangeSender, editor: unknown) {
  const [written, setWritten] = useState<TargetSaveResult>();
  useEffect(() => () => setWritten(undefined), [editor]);
  const { gated, clear } = sender;
  const onWritten = useCallback(
    (result: TargetSaveResult) => {
      setWritten(result);
      if (gated) clear();
    },
    [gated, clear],
  );
  return { written, onWritten };
}
